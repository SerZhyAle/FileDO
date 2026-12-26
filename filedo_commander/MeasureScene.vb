Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Windows.Threading

' The measured scene of FILEDO-0400, run by scripts\measure-commander-list.ps1 on the stage machine:
'
'   filedo_commander.exe --measure <out.json> [--items 100000] [--lang en] [--folder <path>]
'       Both panels get <items> rows (names in the language's own script), the window shows, then:
'       scroll  - one row per frame in both panels for 300 frames; every frame interval and every
'                 list render time is recorded;
'       pagedown - 60 Page Down presses on the left panel; each sample is the time from the key to
'                 the next frame after the list has drawn;
'       folder  - with --folder, the right panel shows that folder three times; read time and the
'                 time until the rows are on screen.
'       The JSON holds the raw samples, the display scale the window really had, and p50/p95/max.
'   filedo_commander.exe --measure-start <out.json>
'       Writes the time from process start to the first drawn window, then closes.
'
' Settings go to a scratch folder and FileDO's values are not written; the window closes itself.
Friend NotInheritable Class MeasureScene

    Private Const ScrollFrames As Integer = 300
    Private Const PageDowns As Integer = 60
    Private Const FolderRuns As Integer = 3

    Private ReadOnly _out As String
    Private ReadOnly _items As Integer
    Private ReadOnly _lang As String
    Private ReadOnly _folder As String
    Private _window As CommanderWindow
    Private ReadOnly _frameMs As New List(Of Double)()
    Private ReadOnly _renderMs As New List(Of Double)()
    Private ReadOnly _pageMs As New List(Of Double)()
    Private ReadOnly _folderReadMs As New List(Of Double)()
    Private ReadOnly _folderShowMs As New List(Of Double)()
    Private _scratch As String
    Private _exitCode As Integer = 1
    Private _error As String

    Private Sub New(out As String, items As Integer, lang As String, folder As String)
        _out = out
        _items = items
        _lang = lang
        _folder = folder
    End Sub

    Friend Shared Function IsMeasure(args As String()) As Boolean
        Return args IsNot Nothing AndAlso args.Any(Function(a) String.Equals(a, "--measure", StringComparison.OrdinalIgnoreCase) OrElse
                                                               String.Equals(a, "--measure-start", StringComparison.OrdinalIgnoreCase))
    End Function

    Private Shared Function Arg(args As String(), name As String) As String
        For i = 0 To args.Length - 2
            If String.Equals(args(i), name, StringComparison.OrdinalIgnoreCase) Then Return args(i + 1)
        Next
        Return Nothing
    End Function

    Friend Shared Function Run(args As String()) As Integer
        Dim startOut = Arg(args, "--measure-start")
        If startOut IsNot Nothing Then Return RunStart(startOut)
        Dim out = Arg(args, "--measure")
        If String.IsNullOrEmpty(out) Then Return 2
        Dim items = 100000
        Dim text = Arg(args, "--items")
        If text IsNot Nothing Then items = Integer.Parse(text, CultureInfo.InvariantCulture)
        Dim lang = If(Arg(args, "--lang"), "en")
        Dim scene As New MeasureScene(Path.GetFullPath(out), items, lang, Arg(args, "--folder"))
        Return scene.Execute()
    End Function

    ' ---- start time -------------------------------------------------------------------------------

    Private Shared Function RunStart(out As String) As Integer
        Dim app As New Application() With {.ShutdownMode = ShutdownMode.OnMainWindowClose}
        Dim scratch = Path.Combine(Path.GetTempPath(), "filedo_commander_measure_" & Guid.NewGuid().ToString("N"))
        Dim window As New CommanderWindow(New SettingsStore(scratch, "MEASURE"))
        AddHandler window.ContentRendered,
            Sub()
                window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(
                    Sub()
                        Dim started = Process.GetCurrentProcess().StartTime
                        Dim ms = (DateTime.Now - started).TotalMilliseconds
                        File.WriteAllText(out, "{""startToFirstFrameMs"":" & ms.ToString("0.0", CultureInfo.InvariantCulture) & "}", Encoding.UTF8)
                        window.Close()
                    End Sub))
            End Sub
        Dim code = app.Run(window)
        Try
            Directory.Delete(scratch, True)
        Catch
        End Try
        Return code
    End Function

    ' ---- the scene --------------------------------------------------------------------------------

    Private Function Execute() As Integer
        SharedPrefs.LanguageOverride = _lang
        _scratch = Path.Combine(Path.GetTempPath(), "filedo_commander_measure_" & Guid.NewGuid().ToString("N"))
        Dim app As New Application() With {.ShutdownMode = ShutdownMode.OnMainWindowClose}
        AddHandler app.DispatcherUnhandledException,
            Sub(s, e)
                _error = e.Exception.ToString()
                e.Handled = True
                Finish()
            End Sub
        _window = New CommanderWindow(New SettingsStore(_scratch, "MEASURE"))
        _window.StartFolder = Nothing
        _window.WindowStartupLocation = WindowStartupLocation.CenterScreen
        Dim area = SystemParameters.WorkArea
        _window.Width = area.Width * 0.9
        _window.Height = area.Height * 0.9
        _window.LeftView.List.SetItems(Synthetic(_items, _lang))
        _window.RightView.List.SetItems(Synthetic(_items, _lang))
        AddHandler _window.ContentRendered, Sub() _window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(AddressOf StartScroll))
        app.Run(_window)
        Try
            Directory.Delete(_scratch, True)
        Catch
        End Try
        Return _exitCode
    End Function

    ' Names in the language's own letters, so text shaping in that script is what gets measured.
    Friend Shared Function Synthetic(count As Integer, lang As String) As List(Of PanelItem)
        Dim words As String()
        Select Case lang
            Case "ru" : words = {"отчёт", "фото", "письмо", "договор", "сводка"}
            Case "uk" : words = {"звіт", "світлина", "лист", "угода", "підсумок"}
            Case "de" : words = {"Größenübersicht", "Bericht", "Prüfung", "Straße", "Änderung"}
            Case "fr" : words = {"résumé", "société", "être", "façade", "élément"}
            Case Else : words = {"report", "photo", "letter", "contract", "summary"}
        End Select
        Dim exts = {"txt", "jpg", "docx", "mp4", "pdf", "zip"}
        Dim rnd As New Random(400)
        Dim baseDate As New DateTime(2026, 1, 1, 8, 0, 0)
        Dim list As New List(Of PanelItem)(count + 1) From {PanelItem.Parent()}
        For i = 1 To count
            Dim word = words(i Mod words.Length)
            If i Mod 10 = 0 Then
                list.Add(New PanelItem(word & " " & i.ToString("D6", CultureInfo.InvariantCulture), 0, baseDate.AddMinutes(-i), True, FileAttributes.Directory))
            Else
                Dim name = word & "_" & i.ToString("D6", CultureInfo.InvariantCulture) & "." & exts(i Mod exts.Length)
                list.Add(New PanelItem(name, CLng(rnd.NextDouble() * 5000000000.0), baseDate.AddMinutes(-i * 7), False))
            End If
        Next
        Return list
    End Function

    Private _lastFrame As TimeSpan = TimeSpan.Zero
    Private _frames As Integer

    Private Sub StartScroll()
        AddHandler _window.LeftView.List.Rendered, AddressOf OnListRendered
        AddHandler CompositionTarget.Rendering, AddressOf OnScrollFrame
    End Sub

    Private Sub OnListRendered(sender As Object, ms As Double)
        _renderMs.Add(ms)
    End Sub

    Private Sub OnScrollFrame(sender As Object, e As EventArgs)
        Dim t = DirectCast(e, RenderingEventArgs).RenderingTime
        If t = _lastFrame Then Return
        If _lastFrame <> TimeSpan.Zero Then _frameMs.Add((t - _lastFrame).TotalMilliseconds)
        _lastFrame = t
        _frames += 1
        If _frames > ScrollFrames Then
            RemoveHandler CompositionTarget.Rendering, AddressOf OnScrollFrame
            RemoveHandler _window.LeftView.List.Rendered, AddressOf OnListRendered
            _window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(AddressOf StartPageDown))
            Return
        End If
        _window.LeftView.List.ScrollTo(_window.LeftView.List.TopIndex + 1)
        _window.RightView.List.ScrollTo(_window.RightView.List.TopIndex + 1)
    End Sub

    ' ---- Page Down --------------------------------------------------------------------------------

    Private ReadOnly _watch As New Stopwatch()
    Private _drawn As Boolean
    Private _presses As Integer

    Private Sub StartPageDown()
        _window.LeftView.List.MoveCursor(0)
        AddHandler _window.LeftView.List.Rendered, AddressOf OnPageRendered
        AddHandler CompositionTarget.Rendering, AddressOf OnPageFrame
        _window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(AddressOf PressPageDown))
    End Sub

    Private Sub PressPageDown()
        _drawn = False
        _watch.Restart()
        _window.LeftView.List.HandleKey(Key.PageDown, ModifierKeys.None)
    End Sub

    Private Sub OnPageRendered(sender As Object, ms As Double)
        _drawn = True
    End Sub

    ' The first frame tick after the list drew closes the sample.
    Private Sub OnPageFrame(sender As Object, e As EventArgs)
        If Not _watch.IsRunning OrElse Not _drawn Then Return
        _watch.Stop()
        _pageMs.Add(_watch.Elapsed.TotalMilliseconds)
        _presses += 1
        If _presses >= PageDowns Then
            RemoveHandler CompositionTarget.Rendering, AddressOf OnPageFrame
            RemoveHandler _window.LeftView.List.Rendered, AddressOf OnPageRendered
            _window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(AddressOf StartFolder))
            Return
        End If
        _window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(AddressOf PressPageDown))
    End Sub

    ' ---- folder -----------------------------------------------------------------------------------

    Private _folderRuns As Integer

    Private Sub StartFolder()
        If String.IsNullOrEmpty(_folder) OrElse _folderRuns >= FolderRuns Then
            _exitCode = 0
            Finish()
            Return
        End If
        _folderRuns += 1
        _window.RightView.List.SetItems(New List(Of PanelItem)())
        Dim view = _window.RightView
        Dim watch = Stopwatch.StartNew()
        Dim shownAt As Double = -1
        Dim onShown As EventHandler(Of FolderReader.Result) = Nothing
        Dim onDrawn As EventHandler(Of Double) = Nothing
        Dim onFrame As EventHandler = Nothing
        onShown = Sub(s, result)
                      RemoveHandler view.FolderShown, onShown
                      _folderReadMs.Add(result.Elapsed.TotalMilliseconds)
                  End Sub
        onDrawn = Sub(s, ms)
                      If view.List.Items.Count > 1 AndAlso shownAt < 0 Then shownAt = watch.Elapsed.TotalMilliseconds
                  End Sub
        onFrame = Sub(s, e)
                      If shownAt < 0 Then Return
                      RemoveHandler CompositionTarget.Rendering, onFrame
                      RemoveHandler view.List.Rendered, onDrawn
                      _folderShowMs.Add(watch.Elapsed.TotalMilliseconds)
                      _window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(AddressOf StartFolder))
                  End Sub
        AddHandler view.FolderShown, onShown
        AddHandler view.List.Rendered, onDrawn
        AddHandler CompositionTarget.Rendering, onFrame
        view.ShowFolder(_folder).ContinueWith(
            Sub(t)
                If t.IsFaulted OrElse t.Result Is Nothing OrElse t.Result.ErrorCode <> 0 Then
                    _window.Dispatcher.BeginInvoke(New Action(
                        Sub()
                            _error = "folder read failed: " & If(t.IsFaulted, t.Exception.InnerException.Message,
                                                                If(t.Result Is Nothing, "cancelled", "error " & t.Result.ErrorCode))
                            Finish()
                        End Sub))
                End If
            End Sub)
    End Sub

    ' ---- result -----------------------------------------------------------------------------------

    Private _finished As Boolean

    Private Sub Finish()
        If _finished Then Return
        _finished = True
        If _error IsNot Nothing Then _exitCode = 1
        Try
            WriteResult()
        Catch ex As Exception
            _exitCode = 1
        End Try
        _window.Close()
    End Sub

    Friend Shared Function Percentile(samples As List(Of Double), p As Double) As Double
        If samples.Count = 0 Then Return Double.NaN
        Dim sorted = samples.OrderBy(Function(x) x).ToList()
        Dim rank = Math.Ceiling(p / 100 * sorted.Count) - 1
        Return sorted(CInt(Math.Max(0, Math.Min(sorted.Count - 1, rank))))
    End Function

    Private Shared Sub WriteSeries(w As Utf8JsonWriter, name As String, samples As List(Of Double))
        w.WriteStartObject(name)
        w.WriteNumber("count", samples.Count)
        If samples.Count > 0 Then
            w.WriteNumber("p50", Math.Round(Percentile(samples, 50), 3))
            w.WriteNumber("p95", Math.Round(Percentile(samples, 95), 3))
            w.WriteNumber("max", Math.Round(samples.Max(), 3))
        Else
            w.WriteNull("p50")
            w.WriteNull("p95")
            w.WriteNull("max")
        End If
        w.WriteStartArray("samples")
        For Each s In samples
            w.WriteNumberValue(Math.Round(s, 3))
        Next
        w.WriteEndArray()
        w.WriteEndObject()
    End Sub

    Private Sub WriteResult()
        Dim dpi = VisualTreeHelper.GetDpi(_window.LeftView.List)
        Using stream = File.Create(_out)
            Using w As New Utf8JsonWriter(stream, New JsonWriterOptions() With {.Indented = True})
                w.WriteStartObject()
                w.WriteString("ticket", "FILEDO-0400")
                w.WriteString("language", _lang)
                w.WriteNumber("items", _items)
                w.WriteNumber("scalePercent", Math.Round(dpi.DpiScaleX * 100))
                w.WriteNumber("rowHeightDip", Math.Round(_window.LeftView.List.RowHeight, 3))
                w.WriteNumber("visibleRows", _window.LeftView.List.VisibleRows)
                w.WriteString("renderTier", (RenderCapability.Tier >> 16).ToString(CultureInfo.InvariantCulture))
                w.WriteString("folder", If(_folder, ""))
                If _error IsNot Nothing Then w.WriteString("error", _error)
                WriteSeries(w, "scrollFrameMs", _frameMs)
                WriteSeries(w, "scrollRenderMs", _renderMs)
                WriteSeries(w, "pageDownMs", _pageMs)
                WriteSeries(w, "folderReadMs", _folderReadMs)
                WriteSeries(w, "folderShowMs", _folderShowMs)
                w.WriteEndObject()
            End Using
        End Using
    End Sub

End Class
