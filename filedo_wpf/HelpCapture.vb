Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' Off-screen WPF help page capture via Sza.UiKit.Probe.PageRenderer (CONTEXT-HELP rule 14).
Public Module HelpCapture

    Private Const DesignWidth As Integer = 1180
    Private Const DesignHeight As Integer = 760

    Public Function Take(page As HelpPageDef, dark As Boolean, file As String) As HelpShot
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
        Dim whole As New Rect(0.0, 0.0, clientW, clientH)
        Dim taken As New List(Of Point)()
        Const apart As Double = 34.0

        For Each e In page.Elements
            If e.Locator = "" Then Continue For
            Dim el = FindElement(page, rendered, e)
            Dim glyph = GlyphOf(page, e, el)
            If glyph <> "" Then shot.Glyphs(e.Id) = glyph
            If el Is Nothing Then Continue For

            Dim r = Rect.Intersect(el.Bounds, whole)
            If r.IsEmpty OrElse r.Width < 6.0 OrElse r.Height < 6.0 Then
                shot.Absent.Add(e.Id)
                Continue For
            End If

            Dim x = r.Left + 2.0
            Dim y = Math.Max(r.Top, 8.0)
            Dim moved = True
            Dim guard = 0
            While moved AndAlso guard < 12
                moved = False
                guard += 1
                For Each q In taken
                    If Math.Abs(q.X - x) < apart AndAlso Math.Abs(q.Y - y) < apart Then
                        y = q.Y + apart
                        moved = True
                    End If
                Next
            End While
            y = Math.Min(y, clientH - 8.0)
            taken.Add(New Point(x, y))
            shot.Pins.Add(New HelpPin() With {
                .ElementId = e.Id,
                .X = 100.0 * x / clientW,
                .Y = 100.0 * y / clientH
            })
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
                    Case "refresh" : Return ById(rendered, "refresh-reports")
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
                    Case "refresh" : Return ById(rendered, "refresh-disks")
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
