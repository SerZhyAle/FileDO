Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Windows
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' Off-screen WPF help page capture via Sza.UiKit.Probe.PageRenderer (CONTEXT-HELP rule 14).
Public Module HelpCapture

    Private Const DesignWidth As Integer = 1180
    Private Const DesignHeight As Integer = 760

    ' Names the Commander program that draws Commander's pages (FILEDO-0500).
    Friend Const CommanderExeVariable As String = "FILEDO_COMMANDER_EXE"
    Private Const CommanderName As String = "filedo_commander.exe"
    Private Const CommanderWaitMs As Integer = 120000

    Friend Function IsCommanderPage(page As HelpPageDef) As Boolean
        Return CommanderHelpContent.Pages.Any(Function(p) String.Equals(p.Id, page.Id, StringComparison.Ordinal))
    End Function

    ' The variable's file, else filedo_commander.exe beside this program, else (in a repository's
    ' dist\bin) the one build.ps1 puts in dist\commander; "" when there is none.
    Friend Function CommanderExe() As String
        Dim chosen = Environment.GetEnvironmentVariable(CommanderExeVariable)
        If Not String.IsNullOrWhiteSpace(chosen) Then
            Return If(File.Exists(chosen), Path.GetFullPath(chosen), "")
        End If
        Dim own = AppContext.BaseDirectory.TrimEnd("\"c)
        Dim beside = Path.Combine(own, CommanderName)
        If File.Exists(beside) Then Return beside
        If String.Equals(Path.GetFileName(own), "bin", StringComparison.OrdinalIgnoreCase) Then
            Dim built = Path.GetFullPath(Path.Combine(own, "..", "commander", CommanderName))
            If File.Exists(built) Then Return built
        End If
        Return ""
    End Function

    ' FILEDO-0489: names a folder of reviewed captures (<page>.<lang>.<theme>.png and .png.json, as
    ' scripts\check-commander-help-capture.ps1 writes them). With it "--build-help" writes Commander's
    ' pages from those pictures and captures nothing.
    Friend Const StageVariable As String = "FILEDO_HELP_STAGE"

    Friend Function StageFolder() As String
        Dim chosen = Environment.GetEnvironmentVariable(StageVariable)
        Return If(String.IsNullOrWhiteSpace(chosen), "", Path.GetFullPath(chosen))
    End Function

    ' Every staged picture the Commander pages need that is missing or is not what its name says.
    Friend Function StageProblems(stage As String) As List(Of String)
        Dim problems As New List(Of String)()
        For Each lang In HelpPages.HelpLanguages
            For Each page In CommanderHelpContent.Pages
                For Each theme In HelpPages.HelpThemes
                    Dim problem As String = Nothing
                    If TryStaged(stage, page.Id, lang, theme, problem) Is Nothing Then
                        problems.Add(StageName(page.Id, lang, theme) & ": " & problem)
                    End If
                Next
            Next
        Next
        Return problems
    End Function

    Private Function StageName(pageId As String, lang As String, theme As String) As String
        Return pageId & "." & lang & "." & theme & ".png"
    End Function

    ' The data of one staged picture; returns Nothing with a short problem description when missing,
    ' unreadable, or belonging to another page, language, theme or size.
    Private Function TryStaged(stage As String, pageId As String, lang As String, theme As String,
                               ByRef problem As String) As HelpShot
        problem = Nothing
        Dim png = Path.Combine(stage, StageName(pageId, lang, theme))
        If Not IO.File.Exists(png) Then
            problem = "no staged picture"
            Return Nothing
        End If
        If Not IO.File.Exists(png & ".json") Then
            problem = "no staged data"
            Return Nothing
        End If
        Try
            Using doc = JsonDocument.Parse(IO.File.ReadAllText(png & ".json"))
                Dim top = doc.RootElement
                Dim errProp As JsonElement
                If top.TryGetProperty("error", errProp) Then
                    problem = If(errProp.GetString(), "staged capture reported an error")
                    Return Nothing
                End If
                Dim said = top.GetProperty("page").GetString() & " " & top.GetProperty("lang").GetString() & " " & top.GetProperty("theme").GetString()
                If said <> pageId & " " & lang & " " & theme Then
                    problem = "the data is of " & said
                    Return Nothing
                End If
                Dim shot = ShotOf(top)
                Dim drawn = PngSize(png)
                If drawn.Width <> shot.Width OrElse drawn.Height <> shot.Height Then
                    problem = "the data says " & shot.Width.ToString() & "x" & shot.Height.ToString() &
                              ", the picture is " & drawn.Width.ToString() & "x" & drawn.Height.ToString()
                    Return Nothing
                End If
                Return shot
            End Using
        Catch ex As Exception
            ShellLog.Write("read staged help picture", ex)
            problem = "could not read staged data (" & ex.GetType().Name & ")"
            Return Nothing
        End Try
    End Function

    ' The data of one staged picture; throws when the picture or its data is missing or invalid.
    Private Function Staged(stage As String, pageId As String, lang As String, theme As String) As HelpShot
        Dim problem As String = Nothing
        Dim shot = TryStaged(stage, pageId, lang, theme, problem)
        If shot Is Nothing Then Throw New InvalidDataException(problem)
        Return shot
    End Function

    Private Function PngSize(file As String) As Size
        Dim head(23) As Byte
        Using stream = IO.File.OpenRead(file)
            stream.ReadExactly(head, 0, head.Length)
        End Using
        Return New Size(Buffers.Binary.BinaryPrimitives.ReadInt32BigEndian(head.AsSpan(16, 4)),
                        Buffers.Binary.BinaryPrimitives.ReadInt32BigEndian(head.AsSpan(20, 4)))
    End Function

    ' The staged picture, byte for byte, under the name the help pages use.
    Private Function TakeStaged(stage As String, page As HelpPageDef, dark As Boolean, file As String) As HelpShot
        Dim lang = ShellSettings.Language()
        Dim theme = If(dark, "dark", "light")
        Dim shot = Staged(stage, page.Id, lang, theme)
        Dim source = Path.Combine(stage, StageName(page.Id, lang, theme))
        If Not String.Equals(source, Path.GetFullPath(file), StringComparison.OrdinalIgnoreCase) Then IO.File.Copy(source, file, True)
        Return shot
    End Function

    Friend NotInheritable Class CommanderBatchItem
        Public Page As HelpPageDef
        Public Lang As String = "en"
        Public Dark As Boolean
        Public File As String = ""
    End Class

    Friend NotInheritable Class CommanderBatchResult
        Public Shot As HelpShot
        Public Failure As Exception
    End Class

    Private NotInheritable Class PendingBatchEntry
        Public Index As Integer
        Public Item As CommanderBatchItem
        Public Key As String = ""
        Public Target As String = ""
        Public DataFile As String = ""
    End Class

    Friend Function CommanderBatchKey(pageId As String, lang As String, dark As Boolean) As String
        Return pageId & "|" & lang & "|" & If(dark, "dark", "light")
    End Function

    ' Captures many Commander pages in one filedo_commander.exe process, restarting a fresh process
    ' only after a failure, crash or hang to finish the remaining items (FILEDO-1772).
    Friend Function CaptureCommanderBatch(items As IList(Of CommanderBatchItem)) As Dictionary(Of String, CommanderBatchResult)
        Dim results As New Dictionary(Of String, CommanderBatchResult)(StringComparer.Ordinal)
        If items Is Nothing OrElse items.Count = 0 Then Return results
        Dim exe = CommanderExe()
        If exe = "" Then
            Dim missing As New FileNotFoundException(CommanderName & " not found")
            For Each item In items
                results(CommanderBatchKey(item.Page.Id, item.Lang, item.Dark)) = New CommanderBatchResult() With {.Failure = missing}
            Next
            Return results
        End If

        Dim pending As New List(Of PendingBatchEntry)(items.Count)
        For i = 0 To items.Count - 1
            Dim item = items(i)
            Dim target = Path.GetFullPath(item.File)
            Dim dataFile = target & ".json"
            IO.File.Delete(dataFile)
            pending.Add(New PendingBatchEntry() With {
                .Index = i,
                .Item = item,
                .Key = CommanderBatchKey(item.Page.Id, item.Lang, item.Dark),
                .Target = target,
                .DataFile = dataFile
            })
        Next

        Dim scratch = Path.Combine(Path.GetTempPath(), "filedo_help_batch_" & Guid.NewGuid().ToString("N"))
        Dim manifestPath = Path.Combine(scratch, "manifest.json")
        Dim currentPath = manifestPath & ".current"
        Try
            Directory.CreateDirectory(scratch)
            While pending.Count > 0
                Dim arr As New JsonArray()
                For Each entry In pending
                    arr.Add(New JsonObject From {
                        {"index", entry.Index},
                        {"page", entry.Item.Page.Id},
                        {"out", entry.Target},
                        {"lang", entry.Item.Lang},
                        {"theme", If(entry.Item.Dark, "dark", "light")}
                    })
                Next
                IO.File.WriteAllText(manifestPath, arr.ToJsonString())
                IO.File.Delete(currentPath)

                Dim start As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True}
                start.ArgumentList.Add("--help-capture-batch")
                start.ArgumentList.Add(manifestPath)

                Dim timedOut = False
                Dim exitCode = -1
                Using run = Process.Start(start)
                    Dim watch = Stopwatch.StartNew()
                    Dim lastActivityMs = watch.ElapsedMilliseconds
                    Dim lastMarker = ""
                    Dim lastDoneCount = 0
                    While Not run.WaitForExit(1000)
                        Dim marker = ReadMarkerQuietly(currentPath)
                        Dim doneCount = 0
                        For Each entry In pending
                            If IO.File.Exists(entry.DataFile) Then doneCount += 1
                        Next
                        If marker <> lastMarker OrElse doneCount <> lastDoneCount Then
                            lastMarker = marker
                            lastDoneCount = doneCount
                            lastActivityMs = watch.ElapsedMilliseconds
                        ElseIf (watch.ElapsedMilliseconds - lastActivityMs) >= CommanderWaitMs Then
                            timedOut = True
                            run.Kill(True)
                            run.WaitForExit()
                            Exit While
                        End If
                    End While
                    exitCode = run.ExitCode
                End Using

                Dim progressed = False
                Dim remaining As New List(Of PendingBatchEntry)(pending.Count)
                For Each entry In pending
                    If IO.File.Exists(entry.DataFile) Then
                        results(entry.Key) = ReadBatchResult(entry.DataFile, exitCode)
                        progressed = True
                    Else
                        remaining.Add(entry)
                    End If
                Next
                pending = remaining
                If pending.Count = 0 Then Exit While

                If exitCode = 2 Then
                    Dim bad As New InvalidOperationException(CommanderName & " exit 2 (invalid batch manifest)")
                    For Each entry In pending
                        results(entry.Key) = New CommanderBatchResult() With {.Failure = bad}
                    Next
                    Exit While
                End If

                Dim activeText = ReadMarkerQuietly(currentPath)
                Dim activeIndex As Integer
                If Integer.TryParse(activeText.Trim(), activeIndex) Then
                    Dim activeEntry = pending.FirstOrDefault(Function(e) e.Index = activeIndex)
                    If activeEntry IsNot Nothing Then
                        Dim failure As Exception = If(timedOut,
                                                      CType(New TimeoutException(CommanderName & " did not end"), Exception),
                                                      New InvalidOperationException(CommanderName & " wrote no data, exit " & exitCode.ToString()))
                        results(activeEntry.Key) = New CommanderBatchResult() With {.Failure = failure}
                        pending.Remove(activeEntry)
                        progressed = True
                    End If
                End If

                If Not progressed Then
                    Dim failure As Exception = If(timedOut,
                                                  CType(New TimeoutException(CommanderName & " did not end"), Exception),
                                                  New InvalidOperationException(CommanderName & " wrote no data, exit " & exitCode.ToString()))
                    For Each entry In pending
                        results(entry.Key) = New CommanderBatchResult() With {.Failure = failure}
                    Next
                    Exit While
                End If
            End While
        Finally
            For Each item In items
                Try
                    IO.File.Delete(Path.GetFullPath(item.File) & ".json")
                Catch
                End Try
            Next
            Try
                If Directory.Exists(scratch) Then Directory.Delete(scratch, True)
            Catch
            End Try
        End Try
        Return results
    End Function

    Private Function ReadMarkerQuietly(path As String) As String
        If Not IO.File.Exists(path) Then Return ""
        Try
            Using stream As New FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using reader As New StreamReader(stream)
                    Return reader.ReadToEnd()
                End Using
            End Using
        Catch
            Return ""
        End Try
    End Function

    Private Function ReadBatchResult(dataFile As String, exitCode As Integer) As CommanderBatchResult
        Try
            Using doc = JsonDocument.Parse(IO.File.ReadAllText(dataFile))
                Dim top = doc.RootElement
                Dim problem As JsonElement
                If top.TryGetProperty("error", problem) Then
                    Return New CommanderBatchResult() With {.Failure = New InvalidOperationException(problem.GetString())}
                End If
                Return New CommanderBatchResult() With {.Shot = ShotOf(top)}
            End Using
        Catch ex As Exception
            Return New CommanderBatchResult() With {.Failure = If(exitCode <> 0,
                                                                  New InvalidOperationException(CommanderName & " exit " & exitCode.ToString(), ex),
                                                                  ex)}
        Finally
            Try
                IO.File.Delete(dataFile)
            Catch
            End Try
        End Try
    End Function

    ' One Commander page: the program's --help-capture switch writes the picture and its data.
    Private Function TakeCommander(page As HelpPageDef, dark As Boolean, file As String) As HelpShot
        Dim exe = CommanderExe()
        If exe = "" Then Throw New FileNotFoundException(CommanderName & " not found")
        Dim target = Path.GetFullPath(file)
        Dim data = target & ".json"
        IO.File.Delete(data)
        Dim start As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True}
        For Each arg In New String() {"--help-capture", page.Id, "--out", target,
                                      "--lang", ShellSettings.Language(), "--theme", If(dark, "dark", "light")}
            start.ArgumentList.Add(arg)
        Next
        Try
            Using run = Process.Start(start)
                If Not run.WaitForExit(CommanderWaitMs) Then
                    run.Kill(True)
                    Throw New TimeoutException(CommanderName & " did not end")
                End If
                If Not IO.File.Exists(data) Then Throw New InvalidOperationException(CommanderName & " wrote no data, exit " & run.ExitCode.ToString())
                Using doc = JsonDocument.Parse(IO.File.ReadAllText(data))
                    Dim top = doc.RootElement
                    Dim problem As JsonElement
                    If top.TryGetProperty("error", problem) Then Throw New InvalidOperationException(problem.GetString())
                    If run.ExitCode <> 0 Then Throw New InvalidOperationException(CommanderName & " exit " & run.ExitCode.ToString())
                    Return ShotOf(top)
                End Using
            End Using
        Finally
            IO.File.Delete(data)
        End Try
    End Function

    Private Function ShotOf(data As JsonElement) As HelpShot
        Dim shot As New HelpShot() With {
            .Width = data.GetProperty("width").GetInt32(),
            .Height = data.GetProperty("height").GetInt32()
        }
        For Each p In data.GetProperty("pins").EnumerateArray()
            shot.Pins.Add(New HelpPin() With {
                .ElementId = p.GetProperty("id").GetString(),
                .X = p.GetProperty("x").GetDouble(),
                .Y = p.GetProperty("y").GetDouble()
            })
        Next
        For Each id In data.GetProperty("absent").EnumerateArray()
            shot.Absent.Add(id.GetString())
        Next
        For Each g In data.GetProperty("glyphs").EnumerateObject()
            If GlyphProvenance.HasGlyph(g.Value.GetString()) Then shot.Glyphs(g.Name) = g.Value.GetString()
        Next
        Return shot
    End Function

    Public Function Take(page As HelpPageDef, dark As Boolean, file As String) As HelpShot
        If IsCommanderPage(page) Then
            Dim stage = StageFolder()
            Return If(stage = "", TakeCommander(page, dark, file), TakeStaged(stage, page, dark, file))
        End If
        Dim parts = page.Capture.Split("|"c)
        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedDemo = HistoryPageSpec.DemoRowsForCapture
        Dim savedReads = DiskManagerController.SuppressReadsForTest
        Dim savedWelcome = DiskManagerController.SuppressWelcomeForTest
        Dim savedSnap = DiskManagerController.SyntheticSnapshotForTest
        Dim savedDisks = DiskManagerController.SyntheticDisksForTest

        If savedValues Is Nothing Then ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
        For Each gid In New String() {"appearance", "history", "startup", "windows", "context-menu", "context-menu-folders"}
            ShellSettings.SetSettingsGroupExpanded(gid, True)
        Next
        HistoryPageSpec.DemoRowsForCapture = HistoryPageSpec.SyntheticDemoRows()
        DiskManagerController.SuppressReadsForTest = True
        DiskManagerController.SuppressWelcomeForTest = True
        Dim problem = ""
        Dim synthSnap = DiskSnapshot.Parse(Capture.SampleSnapshotLine(), problem)
        DiskManagerController.SyntheticSnapshotForTest = synthSnap
        DiskManagerController.SyntheticDisksForTest = New VdDisksDoc()

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            FileDoKitHost.EnsureKitSession(host, ownsHost)
            Dim savedTheme = host.ThemeOverride
            Try
                host.ThemeOverride = If(dark, "dark", "light")
                Dim jobCtrl As New JobSessionController()
                Dim dmCtrl As New DiskManagerController(host)

                Dim lang = ShellSettings.Language()
                Dim scene As New ProbeScene() With {
                    .Language = lang,
                    .Theme = If(dark, "dark", "light"),
                    .Profile = KitProfile.Compact,
                    .ScalePercent = 100,
                    .SetId = "unpackaged"
                }

                Dim rendered As RenderedPage
                Select Case parts(0)
                    Case "shell"
                        Dim railKey = parts(1)
                        Dim target = If(parts.Length > 2, parts(2), "")
                        Dim sz = SizeOf(parts, 3, DesignWidth, DesignHeight)
                        scene.Size = sz.Width.ToString() & "x" & sz.Height.ToString()
                        If Not String.IsNullOrEmpty(target) Then jobCtrl.PendingJobTarget = target
                        Dim shellSpec = ShellWindowSpec.CreateWindowSpec(host, jobCtrl)
                        rendered = PageRenderer.RenderPage(shellSpec, railKey, scene, host)
                    Case "disk-manager"
                        Dim sz = SizeOf(parts, 1, 1400, 700)
                        scene.Size = sz.Width.ToString() & "x" & sz.Height.ToString()
                        scene.State = "default"
                        Dim dmSpec = DiskManagerWindowSpec.CreateWindowSpec(host, dmCtrl)
                        rendered = PageRenderer.RenderPage(dmSpec, "disk-manager", scene, host)
                    Case Else
                        Throw New InvalidOperationException("no capture recipe for " & page.Capture)
                End Select

                rendered.SavePng(file)
                Return PinsFor(page, rendered)
            Finally
                host.ThemeOverride = savedTheme
            End Try
        Finally
            If ownsHost Then host?.Dispose()
            ShellSettings.ValuesForTest = savedValues
            HistoryPageSpec.DemoRowsForCapture = savedDemo
            DiskManagerController.SuppressReadsForTest = savedReads
            DiskManagerController.SuppressWelcomeForTest = savedWelcome
            DiskManagerController.SyntheticSnapshotForTest = savedSnap
            DiskManagerController.SyntheticDisksForTest = savedDisks
        End Try
    End Function

    Private Function SizeOf(parts As String(), index As Integer, defaultWidth As Integer, defaultHeight As Integer) As Size
        If parts.Length > index Then
            Dim xy = parts(index).Split("x"c)
            Dim w As Integer, h As Integer
            If xy.Length = 2 AndAlso Integer.TryParse(xy(0), w) AndAlso Integer.TryParse(xy(1), h) Then
                Return New Size(w, h)
            End If
        End If
        Return New Size(defaultWidth, defaultHeight)
    End Function

    Private Function PinsFor(page As HelpPageDef, rendered As RenderedPage) As HelpShot
        Dim clientW = Math.Max(1.0, rendered.ClientSize.Width)
        Dim clientH = Math.Max(1.0, rendered.ClientSize.Height)
        Dim shot As New HelpShot() With {
            .Width = rendered.PixelWidth,
            .Height = rendered.PixelHeight
        }
        Dim taken As New List(Of Point)()

        For Each e In page.Elements
            If e.Locator = "" Then Continue For
            Dim el = FindElement(page, rendered, e)
            Dim glyph = GlyphOf(page, e, el)
            If glyph <> "" Then shot.Glyphs(e.Id) = glyph
            If el Is Nothing Then Continue For

            If Not HelpPins.TryPlace(shot, e.Id, el.Bounds, clientW, clientH, taken) Then shot.Absent.Add(e.Id)
        Next
        Return shot
    End Function

    Private Function FindElement(page As HelpPageDef, rendered As RenderedPage, e As HelpElementDef) As RenderedElement
        Dim direct = rendered.Elements.FirstOrDefault(Function(x) String.Equals(x.AutomationId, e.Locator, StringComparison.Ordinal))
        If direct IsNot Nothing Then Return direct

        If e.Locator = "help:help" Then
            Return rendered.Elements.FirstOrDefault(Function(x) x.AutomationId = "@help" OrElse
                                                                x.AutomationId = "open-help-page" OrElse
                                                                x.AutomationId = "help:help")
        End If

        If e.Locator.StartsWith("settings-group:", StringComparison.Ordinal) Then
            Dim rest = e.Locator.Substring("settings-group:".Length)
            Dim gid = rest.Split(":"c)(0)
            Return rendered.Elements.FirstOrDefault(Function(x) String.Equals(x.AutomationId, gid, StringComparison.Ordinal))
        End If

        If e.Locator.StartsWith("setting:", StringComparison.Ordinal) Then
            Dim sid = e.Locator.Substring("setting:".Length)
            Dim hits = rendered.Elements.Where(Function(x) String.Equals(x.AutomationId, sid, StringComparison.Ordinal)).ToList()
            If hits.Count > 1 Then Return hits(hits.Count - 1)
            If hits.Count = 1 Then Return hits(0)
            Return Nothing
        End If

        Select Case page.Id
            Case "job-page"
                Select Case e.Id
                    Case "rail" : Return ById(rendered, "rail_group_check")
                End Select
            Case "about"
                Select Case e.Id
                    Case "build" : Return ById(rendered, "about-build")
                    Case "author" : Return ById(rendered, "about-author")
                    Case "links" : Return ById(rendered, "about-links")
                    Case "license" : Return ById(rendered, "about-license")
                    Case "logs" : Return ById(rendered, "send-logs")
                End Select
            Case "history"
                Select Case e.Id
                    Case "state" : Return ById(rendered, "history-status")
                    Case "list" : Return ById(rendered, "history-reports")
                    Case "details" : Return ById(rendered, "details-pane")
                    Case "open" : Return ById(rendered, "open-report")
                    Case "folder" : Return ById(rendered, "show-folder")
                    Case "refresh" : Return ById(rendered, "list-refresh")
                End Select
            Case "disk-manager"
                Select Case e.Id
                    Case "new" : Return ById(rendered, "act-newdisk")
                    Case "add" : Return ById(rendered, "add-to-list")
                    Case "mount" : Return ById(rendered, "act-mount")
                    Case "unmount" : Return ById(rendered, "unmount-selected")
                    Case "open" : Return ById(rendered, "act-opendrive")
                    Case "save" : Return ById(rendered, "act-savenow")
                    Case "more" : Return ById(rendered, "@more")
                    Case "refresh" : Return ById(rendered, "list-refresh")
                    Case "settings" : Return ById(rendered, "open-settings")
                    Case "main" : Return ById(rendered, "open-main-window")
                    Case "filter" : Return ById(rendered, "list-filter")
                    Case "list" : Return ById(rendered, "disk-manager-list")
                    Case "detail" : Return ById(rendered, "details-pane")
                    Case "strip" : Return ById(rendered, "status")
                End Select
        End Select
        Return Nothing
    End Function

    Private Function ById(rendered As RenderedPage, id As String) As RenderedElement
        Return rendered.Elements.FirstOrDefault(Function(x) String.Equals(x.AutomationId, id, StringComparison.Ordinal))
    End Function

    Private Function GlyphOf(page As HelpPageDef, e As HelpElementDef, el As RenderedElement) As String
        If el IsNot Nothing AndAlso el.GlyphIds IsNot Nothing Then
            For Each gid In el.GlyphIds
                If Not String.IsNullOrEmpty(gid) AndAlso GlyphProvenance.HasGlyph(gid) Then
                    Return gid
                End If
            Next
        End If
        If e.Id = "help" AndAlso GlyphProvenance.HasGlyph("app.help") Then
            Return "app.help"
        End If
        Return ""
    End Function

End Module
