Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Media.Imaging
Imports System.Windows.Threading
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' The help pictures of Commander (FILEDO-0500), a tooling switch "filedo_win.exe --build-help" calls
' once per page, language and theme:
'
'   filedo_commander.exe --help-capture <page-id> --out <file.png> [--lang en] [--theme dark|light]
'   filedo_commander.exe --help-capture-batch <manifest.json>
'
' It draws the one surface of CommanderHelpContent.Pages over demo files and a scratch settings store,
' both under <system drive>\FileDO-demo (no user name in any path on screen), and writes the PNG plus
' <file.png>.json: width, height, pins, absent elements with the reason of each, glyph ids.
' The windows open off the screen. Nothing of the user's settings is read or written.
' Batch mode takes a JSON array of {"index", "page", "out", "lang", "theme"} entries, groups them by
' language and theme, creates the demo folder and WPF Application once, and stops after the first
' failing item so the caller can restart cleanly for the remaining items.
' Exit 0 written, 1 failed (the JSON holds "error"), 2 bad arguments.
Partial Friend NotInheritable Class HelpCaptureScene

    Friend Const Switch As String = "--help-capture"
    Friend Const BatchSwitch As String = "--help-capture-batch"

    Private Const DemoName As String = "FileDO-demo"
    Private Const DemoMarker As String = ".filedo-help-demo"
    Private Const WindowWidth As Double = 1180
    Private Const WindowHeight As Double = 760
    Private Const SettingsSize As String = "1000x900"
    ' Taller Settings pages with multiple open groups or lists.
    Private Const TallSettingsSize As String = "1000x1200"
    ' The longest pages: a group per queue (Jobs and queues) and a row per colour role (Colours).
    Private Const QueuesSettingsSize As String = "1000x1600"
    Private Const OffScreen As Double = -20000
    Private Const WatchdogSeconds As Integer = 90

    ' One thing found in a picture that a locator can name.
    Private NotInheritable Class Found
        Public Id As String = ""
        Public Bounds As Rect
        Public Glyph As String = ""
    End Class

    Private NotInheritable Class Picture
        Public Width As Integer
        Public Height As Integer
        Public ClientWidth As Double
        Public ClientHeight As Double
        Public ReadOnly Elements As New List(Of Found)()
    End Class

    Private NotInheritable Class CaptureJob
        Public Index As Integer
        Public Page As HelpPageDef
        Public Out As String = ""
        Public Lang As String = "en"
        Public Theme As String = "dark"
    End Class

    Private _page As HelpPageDef
    Private _out As String
    Private _lang As String
    Private _theme As String
    Private _demo As String
    Private _error As String
    Private _written As Boolean
    Private _currentPath As String

    Private Sub New(page As HelpPageDef, out As String, lang As String, theme As String)
        _page = page
        _out = out
        _lang = lang
        _theme = theme
    End Sub

    Friend Shared Function IsCapture(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length > 0 AndAlso String.Equals(args(0), Switch, StringComparison.OrdinalIgnoreCase)
    End Function

    Friend Shared Function IsBatch(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Length > 0 AndAlso String.Equals(args(0), BatchSwitch, StringComparison.OrdinalIgnoreCase)
    End Function

    Friend Shared Function Run(args As String()) As Integer
        If args.Length < 2 OrElse args.Length Mod 2 <> 0 Then Return 2
        Dim page = CommanderHelpContent.Pages.FirstOrDefault(Function(p) String.Equals(p.Id, args(1), StringComparison.Ordinal))
        Dim out As String = Nothing
        Dim lang = "en"
        Dim theme = "dark"
        For i = 2 To args.Length - 2 Step 2
            Select Case args(i).ToLowerInvariant()
                Case "--out" : out = args(i + 1)
                Case "--lang" : lang = args(i + 1).ToLowerInvariant()
                Case "--theme" : theme = args(i + 1).ToLowerInvariant()
                Case Else : Return 2
            End Select
        Next
        If page Is Nothing OrElse String.IsNullOrWhiteSpace(out) Then Return 2
        If Not SharedPrefs.Languages.Contains(lang) OrElse (theme <> "dark" AndAlso theme <> "light") Then Return 2
        Dim fullOut = Path.GetFullPath(out)
        Dim job As New CaptureJob() With {.Index = 0, .Page = page, .Out = fullOut, .Lang = lang, .Theme = theme}
        Dim scene As New HelpCaptureScene(page, fullOut, lang, theme)
        Return scene.ExecuteJobs({job}, Nothing)
    End Function

    Friend Shared Function RunBatch(args As String()) As Integer
        If args Is Nothing OrElse args.Length <> 2 OrElse String.IsNullOrWhiteSpace(args(1)) Then Return 2
        Dim manifestPath = Path.GetFullPath(args(1))
        If Not File.Exists(manifestPath) Then Return 2
        Dim jobs = ReadManifest(manifestPath)
        If jobs Is Nothing Then Return 2
        If jobs.Count = 0 Then Return 0
        Dim first = jobs(0)
        Dim scene As New HelpCaptureScene(first.Page, first.Out, first.Lang, first.Theme)
        Return scene.ExecuteJobs(jobs, manifestPath & ".current")
    End Function

    Private Shared Function ReadManifest(manifestPath As String) As List(Of CaptureJob)
        Try
            Dim arr = TryCast(JsonNode.Parse(File.ReadAllText(manifestPath)), JsonArray)
            If arr Is Nothing Then Return Nothing
            Dim jobs As New List(Of CaptureJob)(arr.Count)
            For i = 0 To arr.Count - 1
                Dim obj = TryCast(arr(i), JsonObject)
                If obj Is Nothing Then Return Nothing
                Dim pageId = ReadString(obj, "page")
                Dim outPath = ReadString(obj, "out")
                Dim lang = If(ReadString(obj, "lang"), "").ToLowerInvariant()
                Dim theme = If(ReadString(obj, "theme"), "").ToLowerInvariant()
                Dim index = 0
                If Not TryReadIndex(obj, i, index) Then Return Nothing
                Dim page = CommanderHelpContent.Pages.FirstOrDefault(Function(p) String.Equals(p.Id, pageId, StringComparison.Ordinal))
                If page Is Nothing OrElse String.IsNullOrWhiteSpace(outPath) Then Return Nothing
                If Not SharedPrefs.Languages.Contains(lang) OrElse (theme <> "dark" AndAlso theme <> "light") Then Return Nothing
                jobs.Add(New CaptureJob() With {
                    .Index = index,
                    .Page = page,
                    .Out = Path.GetFullPath(outPath),
                    .Lang = lang,
                    .Theme = theme
                })
            Next
            Return jobs
        Catch
            Return Nothing
        End Try
    End Function

    Private Shared Function ReadString(obj As JsonObject, name As String) As String
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(name, node) OrElse node Is Nothing Then Return Nothing
        Dim value = TryCast(node, JsonValue)
        If value Is Nothing Then Return Nothing
        Dim text As String = Nothing
        Return If(value.TryGetValue(Of String)(text), text, Nothing)
    End Function

    Private Shared Function TryReadIndex(obj As JsonObject, fallback As Integer, ByRef result As Integer) As Boolean
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue("index", node) OrElse node Is Nothing Then
            result = fallback
            Return True
        End If
        Dim value = TryCast(node, JsonValue)
        If value Is Nothing Then Return False
        Return value.TryGetValue(Of Integer)(result)
    End Function

    Private Function ExecuteJobs(jobs As IList(Of CaptureJob), currentPath As String) As Integer
        ' One capture at a time: they share the demo folder.
        Using gate As New Mutex(False, "Local\FileDOCommander.HelpCapture")
            Try
                If Not gate.WaitOne(TimeSpan.FromSeconds(WatchdogSeconds)) Then Return Fail("another help capture does not end")
            Catch ex As AbandonedMutexException
                ' The earlier capture died; the mutex is ours now.
            End Try
            Try
                Return CaptureJobsLocked(jobs, currentPath)
            Finally
                gate.ReleaseMutex()
            End Try
        End Using
    End Function

    Private Function CaptureJobsLocked(jobs As IList(Of CaptureJob), currentPath As String) As Integer
        _currentPath = currentPath
        ' A dialog or message box nobody answers must not leave the generator waiting.
        Using watchdog As New Timer(Sub(state)
                                        Fail("the capture did not end in " & WatchdogSeconds.ToString() & " s")
                                        Environment.Exit(1)
                                    End Sub, Nothing, Timeout.InfiniteTimeSpan, Timeout.InfiniteTimeSpan)
            Try
                _demo = CreateDemo()
                CommanderPlace.PointerFileOverride = Path.Combine(_demo, "settings-folder.txt")
                Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", Path.Combine(_demo, "state"))
                ' The person's own exchange sign-in and published folders stay out of it: a picture must not connect
                ' to the account or start the share worker, which would outlive the capture.
                Environment.SetEnvironmentVariable(CommanderAppData.EnvVar, Path.Combine(_demo, "appdata"))

                Dim app As New Application() With {.ShutdownMode = ShutdownMode.OnExplicitShutdown}
                AddHandler app.DispatcherUnhandledException,
                    Sub(s, e)
                        _error = e.Exception.GetType().Name & ": " & e.Exception.Message
                        e.Handled = True
                        app.Shutdown()
                    End Sub
                app.Dispatcher.BeginInvoke(New Action(Async Sub()
                                                          Try
                                                              Await DrawAllJobs(app, jobs, watchdog)
                                                          Catch ex As Exception
                                                              If _error Is Nothing Then _error = ex.GetType().Name & ": " & ex.Message
                                                          Finally
                                                              app.Shutdown()
                                                          End Try
                                                      End Sub))
                app.Run()
                If _error IsNot Nothing Then Return Fail(_error)
                Return If(_written, 0, Fail("no picture was drawn"))
            Catch ex As Exception
                Return Fail(ex.GetType().Name & ": " & ex.Message)
            Finally
                watchdog.Change(Timeout.InfiniteTimeSpan, Timeout.InfiniteTimeSpan)
                CommanderPlace.InstallFolderForCapture = Nothing
                SevenZip.Reset()
                CommanderPlace.PointerFileOverride = Nothing
                SharedPrefs.ValuesForTest = Nothing
                SharedPrefs.LanguageOverride = Nothing
                RemoveDemo(_demo)
                DeleteFileQuietly(_currentPath)
            End Try
        End Using
    End Function

    Private Sub SetCurrent(index As Integer)
        If String.IsNullOrEmpty(_currentPath) Then Return
        Try
            File.WriteAllText(_currentPath, index.ToString(Globalization.CultureInfo.InvariantCulture))
        Catch
        End Try
    End Sub

    Private Shared Sub DeleteDirectoryQuietly(path As String)
        If String.IsNullOrEmpty(path) OrElse Not Directory.Exists(path) Then Return
        Try
            Directory.Delete(path, True)
        Catch
        End Try
    End Sub

    Private Shared Sub DeleteFileQuietly(path As String)
        If String.IsNullOrEmpty(path) OrElse Not File.Exists(path) Then Return
        Try
            File.Delete(path)
        Catch
        End Try
    End Sub

    Private Function Fail(message As String) As Integer
        Try
            File.WriteAllText(_out & ".json", New JsonObject From {{"error", message}}.ToJsonString())
        Catch
        End Try
        Return 1
    End Function

    ' ---- the demo folder -------------------------------------------------------------------------

    ' A folder of this switch only: one that is there without the marker is somebody's and stays.
    Private Shared Function CreateDemo() As String
        Dim root = Path.Combine(Path.GetPathRoot(Environment.SystemDirectory), DemoName)
        Dim marker = Path.Combine(root, DemoMarker)
        If Directory.Exists(root) Then
            If Not File.Exists(marker) AndAlso Directory.EnumerateFileSystemEntries(root).Any() Then
                Throw New IOException(root & " exists and is not a help capture folder; move it away")
            End If
            EmptyDemo(root)
        End If
        Directory.CreateDirectory(root)
        File.WriteAllText(marker, "filedo_commander.exe --help-capture")

        Dim stamp As New DateTime(2026, 1, 15, 10, 30, 0)
        Dim documents = Path.Combine(root, "Documents")
        Dim pictures = Path.Combine(root, "Pictures")
        Dim reports = Path.Combine(documents, "Reports")
        For Each folder In {documents, pictures, reports, Path.Combine(documents, "Archive"), Path.Combine(pictures, "Summer")}
            Directory.CreateDirectory(folder)
        Next
        Dim files = {
            Tuple.Create(Path.Combine(documents, "budget.xlsx"), 18432),
            Tuple.Create(Path.Combine(documents, "letter.docx"), 24576),
            Tuple.Create(Path.Combine(documents, "notes.txt"), 912),
            Tuple.Create(Path.Combine(documents, "plan.pdf"), 204800),
            Tuple.Create(Path.Combine(reports, "summary.txt"), 2048),
            Tuple.Create(Path.Combine(pictures, "beach.jpg"), 1572864),
            Tuple.Create(Path.Combine(pictures, "map.png"), 351000)}
        For i = 0 To files.Length - 1
            ' FILEDO-0719: the viewer and quick view show what is inside, so a text file holds text.
            Dim isText = String.Equals(Path.GetExtension(files(i).Item1), ".txt", StringComparison.OrdinalIgnoreCase)
            File.WriteAllBytes(files(i).Item1, If(isText, DemoText(files(i).Item2), New Byte(files(i).Item2 - 1) {}))
            File.SetLastWriteTime(files(i).Item1, stamp.AddDays(-i))
        Next
        For Each folder In Directory.GetDirectories(root, "*", SearchOption.AllDirectories)
            Directory.SetLastWriteTime(folder, stamp)
        Next
        Return root
    End Function

    ' Plain demo lines, repeated and cut to the size the file list shows.
    Private Shared Function DemoText(size As Integer) As Byte()
        Dim lines = "Trip notes" & vbCrLf & vbCrLf &
            "1. Charge the camera and pack two memory cards." & vbCrLf &
            "2. Copy the pictures to the Summer folder every evening." & vbCrLf &
            "3. Keep a second copy on the USB drive." & vbCrLf &
            "4. Print the map before leaving." & vbCrLf & vbCrLf
        Dim text As New StringBuilder()
        While text.Length < size
            text.Append(lines)
        End While
        Return Encoding.ASCII.GetBytes(text.ToString(0, size))
    End Function

    Private Shared Sub RemoveDemo(root As String)
        If root Is Nothing OrElse Not File.Exists(Path.Combine(root, DemoMarker)) Then Return
        Try
            EmptyDemo(root)
            File.Delete(Path.Combine(root, DemoMarker))
            Directory.Delete(root)
        Catch
            ' The next run removes it: the marker goes last, so what is left is still known as ours.
        End Try
    End Sub

    ' Everything in the demo folder but the marker.
    Private Shared Sub EmptyDemo(root As String)
        For Each folder In Directory.GetDirectories(root)
            Directory.Delete(folder, True)
        Next
        For Each name In Directory.GetFiles(root)
            If Not String.Equals(Path.GetFileName(name), DemoMarker, StringComparison.OrdinalIgnoreCase) Then File.Delete(name)
        Next
    End Sub

    ' ---- the surfaces ----------------------------------------------------------------------------

    Private Sub ResetGroupScratch()
        For Each name In {"settings", "totalcmd", "run-cards", "Apps", "Thumbnails", "state", "appdata"}
            DeleteDirectoryQuietly(Path.Combine(_demo, name))
        Next
        DeleteFileQuietly(Path.Combine(_demo, "Documents", "Documents 02.docx"))
    End Sub

    Private Function NewCaptureWindow(store As SettingsStore, theme As String) As CommanderWindow
        Dim window As New CommanderWindow(store, theme) With {.StartFolder = Nothing}
        window.WindowStartupLocation = WindowStartupLocation.Manual
        window.WindowState = WindowState.Normal
        window.Left = OffScreen
        window.Top = 0
        window.Width = WindowWidth
        window.Height = WindowHeight
        window.ShowActivated = False
        window.ShowInTaskbar = False
        ' The jobs strip reads demo cards (there are none), never this computer's jobs.
        window.Feed = New JobFeed(Path.Combine(_demo, "run-cards"))
        ' FILEDO-0425: and no job host of this computer is asked for queues or handed a change.
        window.JobSink = New RecordingSink() With {.Folder = _demo}
        window.StripActionsInline = True
        ' The Sort to bar shows demo folders, never the destinations set in Fast Media Sorter on this computer.
        window.ReadSortSetting = AddressOf DemoSortSetting
        window.RefreshSortBar()
        Return window
    End Function

    Private Async Function PrepareWindowFolders(window As CommanderWindow) As Task
        window.Show()
        Await ShowFolder(window.LeftHost, Path.Combine(_demo, "Documents"))
        Await ShowFolder(window.RightHost, Path.Combine(_demo, "Pictures"))
        Await Idle(window.Dispatcher)
    End Function

    Private Async Function RunOneJob(job As CaptureJob, watchdog As Timer, drawAction As Func(Of Task)) As Task(Of Boolean)
        _page = job.Page
        _out = job.Out
        _lang = job.Lang
        _theme = job.Theme
        _written = False
        _error = Nothing
        SetCurrent(job.Index)
        Directory.CreateDirectory(Path.GetDirectoryName(_out))
        DeleteFileQuietly(_out & ".json")
        watchdog.Change(TimeSpan.FromSeconds(WatchdogSeconds), Timeout.InfiniteTimeSpan)
        Try
            Await drawAction()
            If _error IsNot Nothing Then Return False
            If Not _written Then Throw New InvalidOperationException("no picture was drawn")
            Return True
        Catch ex As Exception
            If _error Is Nothing Then _error = ex.GetType().Name & ": " & ex.Message
            Return False
        Finally
            watchdog.Change(Timeout.InfiniteTimeSpan, Timeout.InfiniteTimeSpan)
        End Try
    End Function

    Private Async Function DrawAllJobs(app As Application, jobs As IList(Of CaptureJob), watchdog As Timer) As Task
        Dim settingsPrefix = CommanderHelpContent.Settings & "-"
        For Each group In jobs.GroupBy(Function(j) Tuple.Create(j.Lang, j.Theme))
            Dim lang = group.Key.Item1
            Dim theme = group.Key.Item2
            ResetGroupScratch()
            SharedPrefs.ValuesForTest = New Dictionary(Of String, Object) From {
                {SharedPrefs.LanguageValueName, lang}, {SharedPrefs.ThemeValueName, theme}}
            SharedPrefs.LanguageOverride = lang

            Dim store As New SettingsStore(Path.Combine(_demo, "settings"), "DEMO")
            ' Total Commander is looked for in the demo folder only, never on this computer.
            store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, Path.Combine(_demo, "totalcmd"))
            store.PcPart.Save()
            CommanderSettings.KitHost(store)
            CommanderSettings.UseStore(store)

            Dim settingsJobs As New List(Of CaptureJob)()
            Dim cleanWindowJobs As New List(Of CaptureJob)()
            Dim quickViewJobs As New List(Of CaptureJob)()
            Dim mainJobs As New List(Of CaptureJob)()
            Dim renameJobs As New List(Of CaptureJob)()
            Dim statsJobs As New List(Of CaptureJob)()
            For Each job In group
                If job.Page.Id.StartsWith(settingsPrefix, StringComparison.Ordinal) Then
                    settingsJobs.Add(job)
                ElseIf job.Page.Id = CommanderHelpContent.Main Then
                    mainJobs.Add(job)
                ElseIf job.Page.Id = CommanderHelpContent.QuickView Then
                    quickViewJobs.Add(job)
                ElseIf job.Page.Id = CommanderHelpContent.RenameMany Then
                    renameJobs.Add(job)
                ElseIf job.Page.Id = CommanderHelpContent.Statistics Then
                    statsJobs.Add(job)
                Else
                    cleanWindowJobs.Add(job)
                End If
            Next
            ' Pages that snapshot the untouched window run before dialogs that move the cursor.
            cleanWindowJobs = cleanWindowJobs.OrderBy(Function(j) If(j.Page.Id = CommanderHelpContent.CommandLine OrElse j.Page.Id = CommanderHelpContent.Tools, 0, 1)).ToList()

            Dim window = NewCaptureWindow(store, theme)
            app.MainWindow = window
            Try
                For Each job In settingsJobs
                    Dim pageId = job.Page.Id.Substring(settingsPrefix.Length)
                    Dim ok = Await RunOneJob(job, watchdog, Function()
                                                                DrawSettings(window, store, pageId)
                                                                Return Task.CompletedTask
                                                            End Function)
                    If Not ok Then Return
                Next

                Dim hasWindowJobs = cleanWindowJobs.Count > 0 OrElse quickViewJobs.Count > 0 OrElse mainJobs.Count > 0 OrElse renameJobs.Count > 0 OrElse statsJobs.Count > 0
                If Not hasWindowJobs Then Continue For

                ' Arm the watchdog while the shared window opens and loads the demo folders.
                Dim firstWindowJob = cleanWindowJobs.Concat(quickViewJobs).Concat(mainJobs).Concat(renameJobs).Concat(statsJobs).First()
                _page = firstWindowJob.Page
                _out = firstWindowJob.Out
                _lang = firstWindowJob.Lang
                _theme = firstWindowJob.Theme
                SetCurrent(firstWindowJob.Index)
                Directory.CreateDirectory(Path.GetDirectoryName(_out))
                DeleteFileQuietly(_out & ".json")
                watchdog.Change(TimeSpan.FromSeconds(WatchdogSeconds), Timeout.InfiniteTimeSpan)
                Try
                    Await PrepareWindowFolders(window)
                Catch ex As Exception
                    If _error Is Nothing Then _error = ex.GetType().Name & ": " & ex.Message
                    Return
                Finally
                    watchdog.Change(Timeout.InfiniteTimeSpan, Timeout.InfiniteTimeSpan)
                End Try

                For Each job In cleanWindowJobs
                    Dim ok = Await RunOneJob(job, watchdog, Function() DrawWindowPage(app, window, job.Page.Id))
                    If Not ok Then Return
                Next
                For Each job In quickViewJobs
                    Dim ok = Await RunOneJob(job, watchdog, Function() DrawWindowPage(app, window, job.Page.Id))
                    If Not ok Then Return
                Next
                For i = 0 To mainJobs.Count - 1
                    Dim job = mainJobs(i)
                    If i = 0 Then
                        Dim ok = Await RunOneJob(job, watchdog, Function() DrawWindowPage(app, window, job.Page.Id))
                        If Not ok Then Return
                    Else
                        Dim fresh = NewCaptureWindow(store, theme)
                        app.MainWindow = fresh
                        Try
                            Dim ok = Await RunOneJob(job, watchdog, Async Function()
                                                                        Await PrepareWindowFolders(fresh)
                                                                        Await DrawWindowPage(app, fresh, job.Page.Id)
                                                                    End Function)
                            If Not ok Then Return
                        Finally
                            fresh.Close()
                            app.MainWindow = window
                        End Try
                    End If
                Next
                For Each job In renameJobs
                    Dim ok = Await RunOneJob(job, watchdog, Function() DrawWindowPage(app, window, job.Page.Id))
                    If Not ok Then Return
                Next
                For i = 0 To statsJobs.Count - 1
                    Dim job = statsJobs(i)
                    If i = 0 Then
                        Dim ok = Await RunOneJob(job, watchdog, Function() DrawWindowPage(app, window, job.Page.Id))
                        If Not ok Then Return
                    Else
                        Dim fresh = NewCaptureWindow(store, theme)
                        app.MainWindow = fresh
                        Try
                            Dim ok = Await RunOneJob(job, watchdog, Async Function()
                                                                        fresh.Show()
                                                                        Await DrawWindowPage(app, fresh, job.Page.Id)
                                                                    End Function)
                            If Not ok Then Return
                        Finally
                            fresh.Close()
                            app.MainWindow = window
                        End Try
                    End If
                Next
            Finally
                window.Close()
            End Try
        Next
    End Function

    Private Async Function DrawWindowPage(app As Application, window As CommanderWindow, pageId As String) As Task
        Select Case pageId
            Case CommanderHelpContent.Main
                Await DrawMain(window)
            Case CommanderHelpContent.CommandLine
                Write(Snapshot(window))
            Case CommanderHelpContent.Viewer
                ' The viewer is a window of its own, not a modal dialog.
                Dim viewer = TextViewerWindow.OpenFile(window, Path.Combine(_demo, "Documents", "notes.txt"), _lang, AddressOf window.Role)
                viewer.Left = OffScreen
                viewer.Top = 0
                Try
                    Await Settle(window.Dispatcher)
                    Write(Snapshot(viewer))
                Finally
                    viewer.Close()
                End Try
            Case CommanderHelpContent.QuickView
                PutCursorOn(window, "notes.txt")
                window.ToggleQuickView(immediate:=True)
                Try
                    Await Idle(window.Dispatcher)
                    Write(Snapshot(window))
                Finally
                    window.CloseQuickView()
                    ResetPanelCursor(window)
                End Try
            Case CommanderHelpContent.Search
                Dim search = window.OpenSearchWindow(showWindow:=False)
                Try
                    search.Show()
                    search.UpdateLayout()
                    Write(Snapshot(search))
                Finally
                    search.Close()
                End Try
            Case CommanderHelpContent.CopyMove
                Try
                    DrawDialog(app, window, "files.copy", "budget.xlsx")
                Finally
                    ResetPanelCursor(window)
                End Try
            Case CommanderHelpContent.ArchivePack
                Dim demoInitial = Path.Combine(_demo, "Pictures", "budget.zip")
                DrawModal(app, window, "archive pack",
                          Sub() ArchivePackDialog.Ask(window, "budget.xlsx", demoInitial, False,
                                                      New String() {"USB"}, _lang, AddressOf window.Role, True))
            Case CommanderHelpContent.Attributes
                Try
                    DrawDialog(app, window, "files.attributes", "Reports")
                Finally
                    ResetPanelCursor(window)
                End Try
            Case CommanderHelpContent.Dates
                Try
                    DrawDialog(app, window, "files.dates", "Reports")
                Finally
                    ResetPanelCursor(window)
                End Try
            Case CommanderHelpContent.FirstStart
                Dim savedCornerLang = window.CornerLanguage
                Try
                    Await DrawFirstStart(window)
                Finally
                    window.CornerLanguage = savedCornerLang
                End Try
            Case CommanderHelpContent.JobsStrip
                SeedJobs()
                Try
                    window.RefreshStrip()
                    Await Settle(window.Dispatcher)
                    Write(Snapshot(window))
                Finally
                    DeleteDirectoryQuietly(Path.Combine(_demo, "run-cards"))
                    window.RefreshStrip()
                End Try
            Case CommanderHelpContent.JobDetails
                SeedJobs()
                Try
                    DrawModal(app, window, "job details", Sub() window.ShowJobDetails(RunningJob))
                Finally
                    DeleteDirectoryQuietly(Path.Combine(_demo, "run-cards"))
                End Try
            Case CommanderHelpContent.Queues
                SeedJobs()
                Try
                    DrawModal(app, window, "queue window", Sub() window.ShowQueues())
                Finally
                    DeleteDirectoryQuietly(Path.Combine(_demo, "run-cards"))
                End Try
            Case CommanderHelpContent.Clashes
                Dim clashing = New String() {"budget.xlsx", "letter.docx", "notes.txt"}.
                    Select(Function(n) Path.Combine(_demo, "Documents", n)).ToList()
                DrawModal(app, window, "clash list",
                          Sub() ClashListWindow.Ask(window, clashing, _lang, AddressOf window.Role))
            Case CommanderHelpContent.Tools
                Write(Snapshot(window))
            Case CommanderHelpContent.RenameMany
                Dim savedPrograms = window.FoundPrograms
                Dim duplicatePath = Path.Combine(_demo, "Documents", "Documents 02.docx")
                Try
                    SeedDemoCyrFlip(window)
                    ' The parent folder preset meets a name that is taken: one row shows the problem.
                    File.WriteAllBytes(duplicatePath, New Byte(99) {})
                    Dim renamed = MultiRename.ReadItems(DemoRenameFiles())
                    DrawModal(app, window, "multi-rename",
                              Sub() window.AskMultiRename(renamed, Path.Combine(_demo, "Documents")),
                              Sub(dialog) ChoosePreset(dialog, "parent"))
                Finally
                    DeleteFileQuietly(duplicatePath)
                    DeleteDirectoryQuietly(Path.Combine(_demo, "Apps"))
                    window.FoundPrograms = savedPrograms
                End Try
            Case CommanderHelpContent.CompareFolders
                Await DrawWindow(window, MakeDemoComparison(window))
            Case CommanderHelpContent.Duplicates
                Await DrawWindow(window, MakeDemoDuplicates(window))
            Case CommanderHelpContent.Statistics
                ' Made-up figures, held in memory only: nothing is written for a picture.
                Dim counted As New UsageDay() With {.Starts = 3, .ActiveSeconds = 5400, .Items = 128}
                counted.Runs("copy.done") = 6
                counted.Runs("delete.done") = 2
                ' The demo folder's own count file: each picture starts from nothing, so all show the same figures.
                File.Delete(window.Statistics.FilePath)
                window.Statistics.Add(counted)
                DrawModal(app, window, "statistics", Sub() window.ShowStatistics())
            Case CommanderHelpContent.ButtonEditor
                Dim demoButton = BarItem.Button(ButtonKind.Action, "tool.backup", caption:="Back up folder")
                demoButton.Key = "Ctrl+Alt+B"
                demoButton.Run.WorkingFolder = Path.Combine(_demo, "Documents")
                demoButton.Run.Parameters = "%P"
                demoButton.Run.RunMode = ButtonRunMode.Background
                demoButton.ShiftClick = New ButtonRun() With {.Target = Path.Combine(_demo, "Pictures")}
                DrawModal(app, window, "button editor",
                          Sub()
                              Dim ed As New ButtonEditor(demoButton, True, New String() {"USB"}, _lang, AddressOf window.Role) With {
                                  .Owner = window, .FontFamily = window.FontFamily}
                              ed.ShowDialog()
                          End Sub)
            Case CommanderHelpContent.ChainEditor
                Dim starter = ChainFiles.Sample()
                DrawModal(app, window, "chain editor",
                          Sub()
                              Dim ed = window.MakeChainEditor(starter, True)
                              ed.Owner = window
                              ed.ShowDialog()
                          End Sub)
            Case Else
                Throw New InvalidOperationException("no capture recipe for " & pageId)
        End Select
    End Function

    Private Function DemoSortSetting(name As String) As String
        Select Case name
            Case "MoveOn1" : Return Path.Combine(_demo, "Pictures", "Summer")
            Case "MoveOn2" : Return Path.Combine(_demo, "Documents", "Archive")
            Case Else : Return ""
        End Select
    End Function

    Private Shared Async Function ShowFolder(host As PanelHost, folder As String) As Task
        host.NavigateTo(folder)
        For i = 1 To 200
            If String.Equals(host.View.Folder, folder, StringComparison.OrdinalIgnoreCase) AndAlso host.View.MessageState Is Nothing Then Return
            Await Task.Delay(50)
        Next
        Throw New TimeoutException("the demo folder did not show")
    End Function

    ' Layout done and the icons that load after it given a moment.
    Private Shared Async Function Idle(dispatcher As Dispatcher) As Task
        Await Task.Delay(700)
        Await dispatcher.InvokeAsync(Sub()
                                     End Sub, DispatcherPriority.ApplicationIdle)
    End Function

    ' Flushes queued layout and idle work without a fixed sleep.
    Private Shared Async Function Settle(dispatcher As Dispatcher) As Task
        Await dispatcher.InvokeAsync(Sub()
                                     End Sub, DispatcherPriority.ApplicationIdle)
    End Function

    Private Shared Sub ResetPanelCursor(window As CommanderWindow)
        window.SetActive(False)
        If window.LeftView.List.Items.Count > 0 Then window.LeftView.List.MoveCursor(0)
    End Sub

    ' The main window with the card F1 shows; the F7 and F8 cells of the key bar stand for the menu
    ' items of the same actions, which a closed menu does not draw.
    Private Async Function DrawMain(window As CommanderWindow) As Task
        For Each button In window.FKeyBar.Children.OfType(Of Button)()
            Dim action = TryCast(button.Tag, CommanderAction)
            If action Is Nothing Then Continue For
            Select Case action.Id
                Case "folder.new" : Automation.AutomationProperties.SetAutomationId(button, "help:new-folder-action")
                Case "files.delete" : Automation.AutomationProperties.SetAutomationId(button, "help:delete-action")
            End Select
        Next
        For Each name In {"Documents", "Pictures"}
            Dim folder = Path.Combine(_demo, name)
            If window.Pins.IndexOf(folder) < 0 Then window.TogglePin(folder)
        Next
        window.ShowHelpCardForCapture()
        Await Settle(window.Dispatcher)
        Write(Snapshot(window))
    End Function

    ' A modal dialog, opened by the window's own action: drawn from inside its message loop, then
    ' closed, so the action does nothing.
    Private Sub DrawDialog(app As Application, window As CommanderWindow, actionId As String, cursorName As String)
        PutCursorOn(window, cursorName)
        DrawModal(app, window, actionId, Sub() window.RunForCapture(actionId))
    End Sub

    ' The left panel active with its cursor on the named entry.
    Private Shared Sub PutCursorOn(window As CommanderWindow, name As String)
        Dim list = window.LeftView.List
        window.SetActive(False)
        For i = 0 To list.Items.Count - 1
            If String.Equals(list.Items(i).Name, name, StringComparison.OrdinalIgnoreCase) Then list.MoveCursor(i)
        Next
    End Sub

    ' Draws the modal window that `open` shows from inside its message loop, then closes it.
    Private Sub DrawModal(app As Application, window As CommanderWindow, what As String, open As Action,
                          Optional prepare As Action(Of Window) = Nothing)
        Dim drawn As Picture = Nothing
        window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(
            Sub()
                Dim dialog = app.Windows.OfType(Of Window)().LastOrDefault(Function(w) w IsNot window AndAlso w.IsVisible)
                If dialog Is Nothing Then Return
                Try
                    dialog.Left = OffScreen
                    dialog.Top = 0
                    prepare?.Invoke(dialog)
                    drawn = Snapshot(dialog)
                Catch ex As Exception
                    _error = ex.GetType().Name & ": " & ex.Message
                Finally
                    dialog.Close()
                End Try
            End Sub))
        open()
        If drawn Is Nothing Then Throw New InvalidOperationException(what & " opened no dialog")
        Write(drawn)
    End Sub

    ' FILEDO-0726: the windows of M6 Part 2, over made-up plans - nothing is compared or searched.
    Private Async Function DrawWindow(window As CommanderWindow, shown As Window) As Task
        Try
            Await Settle(window.Dispatcher)
            Write(Snapshot(shown))
        Finally
            shown.Close()
        End Try
    End Function

    Private Function DemoRenameFiles() As List(Of String)
        Return New String() {"budget.xlsx", "letter.docx", "notes.txt", "plan.pdf"}.
            Select(Function(n) Path.Combine(_demo, "Documents", n)).ToList()
    End Function

    Private Shared Sub ChoosePreset(dialog As Window, id As String)
        Dim box = DirectCast(FindById(dialog, "help:mren-preset"), ComboBox)
        box.SelectedItem = box.Items.OfType(Of ComboBoxItem)().First(Function(i) String.Equals(TryCast(i.Tag, String), id, StringComparison.Ordinal))
    End Sub

    Private Shared Function FindById(node As DependencyObject, id As String) As DependencyObject
        If Automation.AutomationProperties.GetAutomationId(node) = id Then Return node
        For i = 0 To VisualTreeHelper.GetChildrenCount(node) - 1
            Dim found = FindById(VisualTreeHelper.GetChild(node, i), id)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    Private Shared Sub PlaceOffScreen(shown As Window, owner As CommanderWindow)
        shown.Owner = owner
        shown.FontFamily = owner.FontFamily
        shown.WindowStartupLocation = WindowStartupLocation.Manual
        shown.Left = OffScreen
        shown.Top = 0
        shown.Width = 1000
        shown.Height = 560
        shown.ShowActivated = False
        shown.Show()
        ' The comparison window starts by itself when it is loaded; the demo plan comes after that.
        shown.Dispatcher.Invoke(Sub()
                                End Sub, DispatcherPriority.ContextIdle)
    End Sub

    ' One side of a plan row, or one duplicate copy: made-up size and date.
    Private Shared Function DemoFile(size As Long, day As Integer, Optional path As String = "") As JsonObject
        Dim changed As New DateTime(2026, 1, day, 10, 30, 0, DateTimeKind.Local)
        Return New JsonObject From {
            {"path", path}, {"exists", True}, {"size", size},
            {"modTimeUnixNano", (changed.ToUniversalTime() - DateTime.UnixEpoch).Ticks * 100}}
    End Function

    Private Function MakeDemoComparison(owner As CommanderWindow) As Window
        Dim left = Path.Combine(_demo, "Documents")
        Dim right = Path.Combine(_demo, "Backup")
        Dim shown As New SyncWindow(AddressOf owner.Role, _lang, left, right, Function() "")
        PlaceOffScreen(shown, owner)
        Dim absent = Function() New JsonObject From {{"exists", False}}
        Dim row = Function(name As String, result As String, action As String, source As JsonObject, destination As JsonObject) As JsonNode
                      Return New JsonObject From {{"relPath", name}, {"result", result}, {"action", action},
                                                  {"source", source}, {"destination", destination}}
                  End Function
        Dim plan As New JsonObject From {
            {"schemaVersion", 1}, {"operation", "sync"},
            {"items", New JsonArray(
                row("budget.xlsx", "different", "copy-right", DemoFile(18432, 15), DemoFile(17920, 9)),
                row("letter.docx", "different", "unresolved", DemoFile(24576, 14), DemoFile(24610, 14)),
                row("notes.txt", "same", "equal", DemoFile(912, 13), DemoFile(912, 13)),
                row("plan.pdf", "onlyLeft", "copy-right", DemoFile(204800, 12), absent()),
                row("photo list.txt", "onlyRight", "copy-left", absent(), DemoFile(1480, 11)),
                row("old draft.docx", "onlyRight", "delete-right", absent(), DemoFile(20992, 3)))}}
        shown.ShowPlanForCapture(SyncPlan.Parse(plan.ToJsonString()))
        Return shown
    End Function

    Private Function MakeDemoDuplicates(owner As CommanderWindow) As Window
        Dim documents = Path.Combine(_demo, "Documents")
        Dim pictures = Path.Combine(_demo, "Pictures")
        Dim shown As New DuplicateWindow(AddressOf owner.Role, _lang, {documents, pictures}, Function() "",
                                         Function(command) False, _demo)
        PlaceOffScreen(shown, owner)
        Dim group = Function(keeper As JsonObject, others As JsonNode()) As JsonNode
                        Return New JsonObject From {{"keeper", keeper}, {"victims", New JsonArray(others)}}
                    End Function
        Dim plan As New JsonObject From {
            {"schemaVersion", 1}, {"unreadable", 0},
            {"groups", New JsonArray(
                group(DemoFile(1572864, 15, Path.Combine(pictures, "beach.jpg")),
                      {DemoFile(1572864, 9, Path.Combine(pictures, "Summer", "beach (1).jpg")),
                       DemoFile(1572864, 4, Path.Combine(documents, "Archive", "beach.jpg"))}),
                group(DemoFile(204800, 12, Path.Combine(documents, "plan.pdf")),
                      {DemoFile(204800, 6, Path.Combine(documents, "Archive", "plan copy.pdf"))}))}}
        Dim parsed = DuplicatePlan.Parse(plan.ToJsonString())
        parsed.KeepByDate(True)
        shown.ShowPlanForCapture(parsed)
        Return shown
    End Function

    ' FILEDO-0425: three demo jobs for the strip and its windows - one running, one waiting in a queue and
    ' one that ended with problems. Their process is this one, so none of them reads as cut off.
    Private Const RunningJob As String = "j20260115103000-0000000a"

    Private Sub SeedJobs()
        Dim cards = Path.Combine(_demo, "run-cards")
        Directory.CreateDirectory(cards)
        Dim documents = Path.Combine(_demo, "Documents")
        Dim pictures = Path.Combine(_demo, "Pictures")
        Dim own = Process.GetCurrentProcess()
        Dim card = Sub(id As String, verb As String, state As String, place As String, queue As String, args As String())
                       Dim words As New JsonArray()
                       For Each a In args
                           words.Add(CType(JsonValue.Create(a), JsonNode))
                       Next
                       Dim node As New JsonObject From {
                           {"verb", verb}, {"state", state}, {"origin", "owner"}, {"place", place}, {"queue", queue},
                           {"startedAt", DateTimeOffset.Now.ToString("o")}, {"args", words},
                           {"pid", own.Id}, {"pidStart", own.StartTime.ToFileTimeUtc()},
                           {"eventsPath", Path.Combine(cards, id & ".jsonl")}, {"stopPath", Path.Combine(cards, id & ".stop")}}
                       If state = "done" Then
                           node("finishedAt") = DateTimeOffset.Now.ToString("o")
                           node("verdict") = "Failed"
                           node("exitCode") = 1
                       End If
                       File.WriteAllText(Path.Combine(cards, id & ".json"), node.ToJsonString())
                   End Sub
        card(RunningJob, "copy", "running", "line", "", {"copy", documents, Path.Combine(pictures, "Documents")})
        File.WriteAllText(Path.Combine(cards, RunningJob & ".jsonl"),
            "{""kind"":""progress"",""data"":{""doneItems"":3,""totalItems"":7,""doneBytes"":943718,""totalBytes"":2097152," &
            """speedBps"":1048576,""secondsLeft"":12}}" & vbLf)
        card("j20260115103100-0000000b", "backup", "queued", "queue", "USB", {"backup", pictures, "to", documents})
        card("j20260115103200-0000000c", "move", "done", "now", "", {"move", Path.Combine(documents, "Archive"), pictures})
    End Sub

    ' The window is as tall as its content, and the default button has a thicker frame while the window
    ' holds the keyboard focus: the focus is dropped, so the size never depends on what is active on the
    ' desktop. The language mark is the page's language, never this computer's keyboard layout.
    Private Async Function DrawFirstStart(window As CommanderWindow) As Task
        window.CornerLanguage = Function() Globalization.CultureInfo.GetCultureInfo(_lang)
        Dim screen As New FirstStartScreen(window, Nothing, firstStart:=False)
        Dim w = screen.Window
        w.Owner = window
        w.WindowStartupLocation = WindowStartupLocation.Manual
        w.Left = OffScreen
        w.Top = 0
        w.MaxHeight = Double.PositiveInfinity
        w.ShowActivated = False
        w.Show()
        Try
            Await Settle(window.Dispatcher)
            Input.Keyboard.ClearFocus()
            Write(Snapshot(w))
        Finally
            w.Close()
        End Try
    End Function

    ' FILEDO-0614: synthetic demo entries under C:\FileDO-demo for Settings > My programs, Total Commander and User commands.
    Private Sub SeedDemoPrograms(window As CommanderWindow)
        Dim appsDir = Path.Combine(_demo, "Apps")
        Directory.CreateDirectory(appsDir)
        Dim fmsExe = Path.Combine(appsDir, "FastMediaSorter_LITE.exe")
        File.WriteAllBytes(fmsExe, Array.Empty(Of Byte)())
        Dim fmsKnown = ProgramFinder.Known().FirstOrDefault(Function(k) k.Key = "fms")
        If fmsKnown Is Nothing Then Return
        Dim copy As New ProgramCopy() With {.Path = fmsExe, .Source = CopySource.Folder, .Version = "2.1", .Running = False}
        window.FoundPrograms = New List(Of FoundProgram) From {
            New FoundProgram() With {.Program = fmsKnown, .InUse = copy, .Copies = New List(Of ProgramCopy) From {copy}}}
    End Sub

    ' FILEDO-0726: CyrFlip as an installed program, so the optional step of Rename many is on screen.
    Private Sub SeedDemoCyrFlip(window As CommanderWindow)
        Dim appsDir = Path.Combine(_demo, "Apps")
        Directory.CreateDirectory(appsDir)
        Dim exe = Path.Combine(appsDir, "CyrFlip.exe")
        File.WriteAllBytes(exe, Array.Empty(Of Byte)())
        Dim known = ProgramFinder.Known().First(Function(k) k.Key = "cyrflip")
        Dim copy As New ProgramCopy() With {.Path = exe, .Source = CopySource.Folder, .Version = "2.1", .Running = False}
        window.FoundPrograms = New List(Of FoundProgram) From {
            New FoundProgram() With {.Program = known, .InUse = copy, .Copies = New List(Of ProgramCopy) From {copy}}}
    End Sub

    Private Sub SeedDemoTotalCommander()
        Dim tcDir = Path.Combine(_demo, "totalcmd")
        Directory.CreateDirectory(tcDir)
        Dim barPath = Path.Combine(tcDir, "default.bar")
        File.WriteAllText(Path.Combine(tcDir, "wincmd.ini"),
                          "[Configuration]" & vbCrLf &
                          "ShowHiddenSystem=1" & vbCrLf &
                          "[Buttonbar]" & vbCrLf &
                          "Buttonbar=" & barPath & vbCrLf)
        File.WriteAllText(barPath,
                          "[Buttonbar]" & vbCrLf &
                          "Buttoncount=2" & vbCrLf &
                          "cmd1=notepad.exe" & vbCrLf &
                          "param1=%P%N" & vbCrLf &
                          "menu1=Notepad" & vbCrLf &
                          "cmd2=cd " & Path.Combine(_demo, "Documents") & vbCrLf &
                          "menu2=Documents" & vbCrLf)
        File.WriteAllText(Path.Combine(tcDir, "usercmd.ini"),
                          "[em_open_notes]" & vbCrLf &
                          "cmd=notepad.exe" & vbCrLf &
                          "param=%P%N" & vbCrLf &
                          "menu=Open in Notepad" & vbCrLf)
    End Sub

    Private Sub SeedDemoUserCommands(window As CommanderWindow)
        If window.BarSet Is Nothing Then Return
        If window.BarSet.UserCommands.Count > 0 Then Return
        window.BarSet.UserCommands.Add(New UserCommand() With {
            .Id = "cmd_open_notes",
            .Name = "Open notes",
            .Program = "notepad.exe",
            .Parameters = "%P%N",
            .WorkingFolder = Path.Combine(_demo, "Documents"),
            .RunMode = ButtonRunMode.Start})
    End Sub

    Private Sub DrawSettings(window As CommanderWindow, store As SettingsStore, pageId As String)
        Dim savedPrograms = window.FoundPrograms
        Dim savedUserCommands = If(window.BarSet IsNot Nothing, New List(Of UserCommand)(window.BarSet.UserCommands), Nothing)
        Dim hadCacheFolder = store.PcPart.HasKey(SettingsPageThumbnails.KeyCacheFolder)
        Dim savedCacheFolder = store.PcPart.GetString(SettingsPageThumbnails.KeyCacheFolder)
        Dim createdTotalCmd = False
        Try
            ' FILEDO-0615: the 7-Zip row follows the real PC (FILEDO-0445), so the capture hides it and the
            ' help picture shows demo programs only. Reset in Finally so batch pages see the default state.
            If pageId = "my-programs" Then SevenZip.Use(Nothing)
            If pageId = "my-programs" Then SeedDemoPrograms(window)
            If pageId = "rename-presets" Then SeedDemoCyrFlip(window)
            If pageId = "startup-windows" Then
                CommanderPlace.InstallFolderForCapture = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles), "FileDO")
            End If
            If pageId = "total-commander" OrElse pageId = "bars" OrElse pageId = "user-commands" Then
                SeedDemoTotalCommander()
                createdTotalCmd = True
            End If
            If pageId = "user-commands" Then SeedDemoUserCommands(window)
            ' FILEDO-0719: the default cache folder carries the name of the Windows account.
            If pageId = "thumbnails" Then store.PcPart.SetString(SettingsPageThumbnails.KeyCacheFolder, Path.Combine(_demo, "Thumbnails"))
            Dim host = CommanderSettings.KitHost(store)
            Dim context As New SettingsContext With {.Host = host, .Window = Function() window}
            Dim size = SettingsSize
            If pageId = "jobs-queues" OrElse pageId = "colours" Then
                size = QueuesSettingsSize
            ElseIf pageId = "bars" OrElse pageId = "my-programs" OrElse pageId = "total-commander" OrElse pageId = "user-commands" OrElse pageId = "columns" Then
                size = TallSettingsSize
            End If
            Dim scene As New ProbeScene() With {
                .Language = _lang,
                .Theme = _theme,
                .Profile = KitProfile.Compact,
                .ScalePercent = 100,
                .SetId = "unpackaged",
                .Size = size
            }
            Dim rendered = PageRenderer.RenderPage(CommanderSettings.CreateSpec(context), pageId, scene, host)
            rendered.SavePng(_out)
            Dim picture As New Picture() With {
                .Width = rendered.PixelWidth,
                .Height = rendered.PixelHeight,
                .ClientWidth = Math.Max(1.0, rendered.ClientSize.Width),
                .ClientHeight = Math.Max(1.0, rendered.ClientSize.Height)
            }
            For Each e In rendered.Elements
                picture.Elements.Add(New Found() With {
                    .Id = e.AutomationId,
                    .Bounds = e.Bounds,
                    .Glyph = If(e.GlyphIds?.FirstOrDefault(Function(g) Not String.IsNullOrEmpty(g)), "")
                })
            Next
            Write(picture)
        Finally
            If pageId = "my-programs" Then SevenZip.Reset()
            If pageId = "my-programs" OrElse pageId = "rename-presets" Then DeleteDirectoryQuietly(Path.Combine(_demo, "Apps"))
            If pageId = "startup-windows" Then CommanderPlace.InstallFolderForCapture = Nothing
            If createdTotalCmd Then DeleteDirectoryQuietly(Path.Combine(_demo, "totalcmd"))
            If pageId = "thumbnails" Then
                If hadCacheFolder Then
                    store.PcPart.SetString(SettingsPageThumbnails.KeyCacheFolder, savedCacheFolder)
                Else
                    store.PcPart.Remove(SettingsPageThumbnails.KeyCacheFolder)
                End If
            End If
            window.FoundPrograms = savedPrograms
            If savedUserCommands IsNot Nothing AndAlso window.BarSet IsNot Nothing Then
                window.BarSet.UserCommands.Clear()
                window.BarSet.UserCommands.AddRange(savedUserCommands)
            End If
        End Try
    End Sub

    ' ---- the picture and its data ----------------------------------------------------------------

    ' Saves the window's client area at 96 DPI and lists the elements that carry an automation id.
    Private Function Snapshot(window As Window) As Picture
        window.UpdateLayout()
        Dim root = DirectCast(VisualTreeHelper.GetChild(window, 0), FrameworkElement)
        Dim picture As New Picture() With {
            .ClientWidth = Math.Max(1.0, root.ActualWidth),
            .ClientHeight = Math.Max(1.0, root.ActualHeight)
        }
        picture.Width = CInt(Math.Ceiling(picture.ClientWidth))
        picture.Height = CInt(Math.Ceiling(picture.ClientHeight))
        Dim bitmap As New RenderTargetBitmap(picture.Width, picture.Height, 96, 96, PixelFormats.Pbgra32)
        bitmap.Render(root)
        Dim encoder As New PngBitmapEncoder()
        encoder.Frames.Add(BitmapFrame.Create(bitmap))
        Using stream = File.Create(_out)
            encoder.Save(stream)
        End Using
        Collect(root, root, picture.Elements)
        Return picture
    End Function

    Private Shared Sub Collect(node As DependencyObject, root As FrameworkElement, found As List(Of Found))
        Dim element = TryCast(node, FrameworkElement)
        If element IsNot Nothing Then
            If Not element.IsVisible Then Return
            Dim id = Automation.AutomationProperties.GetAutomationId(element)
            If Not String.IsNullOrEmpty(id) Then
                found.Add(New Found() With {
                    .Id = id,
                    .Bounds = element.TransformToAncestor(root).TransformBounds(New Rect(element.RenderSize))
                })
            End If
        End If
        For i = 0 To VisualTreeHelper.GetChildrenCount(node) - 1
            Collect(VisualTreeHelper.GetChild(node, i), root, found)
        Next
    End Sub

    ' The element a locator names. The main page's help is the F1 card, not the command line's button.
    Private Function FindElement(picture As Picture, e As HelpElementDef) As Found
        If e.Locator.StartsWith("setting:", StringComparison.Ordinal) Then
            Dim anchor = e.Locator.Substring("setting:".Length)
            ' No row of the Keys page is called "key-map": the row that shows the map stands for it (FILEDO-0502).
            If anchor = SettingsPageKeys.HelpAnchor Then anchor = "keys-print"
            ' A queue's rows carry the queue's name after the anchor: the first queue's row stands for them.
            If anchor = "queue-rule" OrElse anchor = "queue-hold" Then
                Return picture.Elements.FirstOrDefault(Function(x) x.Id.StartsWith(anchor & "-", StringComparison.Ordinal))
            End If
            ' Each program's show switch is named "show-program-<key>": the first one stands for "program-show".
            If anchor = "program-show" Then
                Return picture.Elements.FirstOrDefault(Function(x) x.Id.StartsWith("show-program-", StringComparison.Ordinal))
            End If
            Return picture.Elements.LastOrDefault(Function(x) String.Equals(x.Id, anchor, StringComparison.Ordinal))
        End If
        Dim id = e.Locator
        If id = "help:help" AndAlso _page.Id = CommanderHelpContent.Main Then id = CommanderWindow.HelpCardCaptureId
        Dim direct = picture.Elements.FirstOrDefault(Function(x) String.Equals(x.Id, id, StringComparison.Ordinal))
        If direct IsNot Nothing OrElse e.Locator <> "help:help" Then Return direct
        ' A Settings page's "?" is the kit's page header button, whose automation id is "help".
        If _page.Id.StartsWith(CommanderHelpContent.Settings & "-", StringComparison.Ordinal) Then
            Dim header = picture.Elements.FirstOrDefault(Function(x) x.Id = "help")
            If header IsNot Nothing Then Return header
        End If
        Return picture.Elements.FirstOrDefault(Function(x) x.Id = "@help" OrElse x.Id = "open-help-page")
    End Function

    ' Why an element the page names is not in its picture.
    Private Function ReasonOf(e As HelpElementDef) As String
        If _page.Id = CommanderHelpContent.Main AndAlso e.Id = "command-list" Then
            Return "the command is only in a menu, and the menu is closed in the picture"
        End If
        If _page.Id = CommanderHelpContent.CommandLine AndAlso e.Id = "history" Then
            Return "the history list drops down on Ctrl+Down and is not part of the window's picture"
        End If
        Return "no element with the locator " & e.Locator & " was found"
    End Function

    Private Sub Write(picture As Picture)
        Dim shot As New HelpShot() With {.Width = picture.Width, .Height = picture.Height}
        Dim reasons As New JsonObject()
        Dim taken As New List(Of Point)()
        For Each e In _page.Elements
            If e.Locator = "" Then Continue For
            Dim found = FindElement(picture, e)
            Dim glyph = If(found Is Nothing, "", found.Glyph)
            If glyph = "" AndAlso e.Id = "help" Then glyph = "app.help"
            If glyph <> "" Then shot.Glyphs(e.Id) = glyph
            If found Is Nothing Then
                shot.Absent.Add(e.Id)
                reasons(e.Id) = ReasonOf(e)
            ElseIf Not HelpPins.TryPlace(shot, e.Id, found.Bounds, picture.ClientWidth, picture.ClientHeight, taken) Then
                shot.Absent.Add(e.Id)
                reasons(e.Id) = "the element is outside the picture or too small to mark"
            End If
        Next

        Dim pins As New JsonArray()
        For Each p In shot.Pins
            pins.Add(New JsonObject From {{"id", p.ElementId}, {"x", p.X}, {"y", p.Y}})
        Next
        Dim absent As New JsonArray()
        For Each id In shot.Absent
            absent.Add(CType(JsonValue.Create(id), JsonNode))
        Next
        Dim glyphs As New JsonObject()
        For Each pair In shot.Glyphs
            glyphs(pair.Key) = pair.Value
        Next
        Dim data As New JsonObject From {
            {"page", _page.Id}, {"lang", _lang}, {"theme", _theme},
            {"width", shot.Width}, {"height", shot.Height},
            {"pins", pins}, {"absent", absent}, {"reasons", reasons}, {"glyphs", glyphs}}
        File.WriteAllText(_out & ".json", data.ToJsonString(New System.Text.Json.JsonSerializerOptions With {.WriteIndented = True}))
        _written = True
    End Sub

End Class
