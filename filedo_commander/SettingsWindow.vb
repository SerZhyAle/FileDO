Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Windows.Interop
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' One line of the page table: a Settings page, built by its own source file (SettingsPage<Name>.vb).
Public NotInheritable Class SettingsPageEntry
    Public ReadOnly Property Id As String
    Public ReadOnly Property Glyph As String
    Public ReadOnly Property Build As Func(Of SettingsContext, PageContent)

    ' The page whose help the help button opens: its own, or a neighbour's until its help is written
    ' (FILEDO-0425 writes the help of the jobs pages).
    Public ReadOnly Property HelpPageId As String

    Public Sub New(id As String, glyph As String, build As Func(Of SettingsContext, PageContent), Optional helpPageId As String = Nothing)
        Me.HelpPageId = If(helpPageId, id)
        Me.Id = id
        Me.Glyph = glyph
        Me.Build = build
    End Sub

    Public ReadOnly Property CaptionKey As String
        Get
            Return "page." & Id
        End Get
    End Property

    Public ReadOnly Property PurposeKey As String
        Get
            Return "page." & Id & ".purpose"
        End Get
    End Property
End Class

' What a page builder reaches: the kit host (and through it the settings store) and the Commander
' window the Settings window belongs to now (it changes when a language or theme choice rebuilds it).
Public NotInheritable Class SettingsContext
    Public Property Host As CommanderKitHost
    Public Property Window As Func(Of CommanderWindow)
End Class

' Commander's Settings window (FILEDO-0465): one instance, not modal, on the kit's settings window. The
' rail keeps the fixed M1 order; a page enters it through one line of Pages and a page that is not
' built yet is left out, with its group when the group has none. Escape or the close box hides the
' window with nothing lost; a second "open Settings" brings it forward at the asked page.
Public NotInheritable Class CommanderSettings

    Public Const WindowId As String = "commander.settings"
    Public Const HelpSurface As String = CommanderHelpContent.Settings
    Public Const TimingFileVariable As String = "FILEDO_COMMANDER_TIMINGS"

    ' The M1 rail: "group|page"; an empty group is a page of its own.
    Public Shared ReadOnly M1Order As String() = {
        "|general",
        "look|colours", "look|file-colours", "look|font-list", "look|columns", "look|thumbnails", "look|layout",
        "panels|folders-tabs", "panels|hotlist", "panels|selection-mouse", "panels|quick-search", "panels|drives-network",
        "keys-bars|keys", "keys-bars|bars", "keys-bars|user-commands",
        "operations|copy-move-delete", "operations|jobs-queues", "operations|history-undo", "operations|when-closes", "operations|questions",
        "find-sort|search", "find-sort|sort-to", "find-sort|rename-presets", "find-sort|compare-sync",
        "programs|my-programs", "programs|viewer", "programs|open-with", "programs|archives", "programs|helper-programs", "programs|add-ons",
        "advanced|startup-windows", "advanced|settings-file", "advanced|total-commander",
        "|about"
    }

    ' The page table: one line per page that exists. Later slices add their line here.
    Public Shared ReadOnly Pages As SettingsPageEntry() = {
        New SettingsPageEntry("general", "app.settings", AddressOf SettingsPageGeneral.Build),
        New SettingsPageEntry("colours", "app.colour", AddressOf SettingsPageColours.Build),
        New SettingsPageEntry("file-colours", "app.theme", AddressOf SettingsPageFileColours.Build),
        New SettingsPageEntry("font-list", "view.list", AddressOf SettingsPageFontList.Build),
        New SettingsPageEntry(SettingsPageColumns.PageId, "action.sort", AddressOf SettingsPageColumns.Build),
        New SettingsPageEntry("thumbnails", "view.grid", AddressOf SettingsPageThumbnails.Build),
        New SettingsPageEntry("layout", "system.split-screen", AddressOf SettingsPageLayout.Build),
        New SettingsPageEntry("folders-tabs", "content.folder", AddressOf SettingsPagePanels.BuildFoldersTabs),
        New SettingsPageEntry("hotlist", "action.favorite", AddressOf SettingsPagePanels.BuildHotlist),
        New SettingsPageEntry("selection-mouse", "app.gestures", AddressOf SettingsPagePanels.BuildSelectionMouse),
        New SettingsPageEntry("quick-search", "action.filter", AddressOf SettingsPagePanels.BuildQuickSearch),
        New SettingsPageEntry("drives-network", "source.network-folder", AddressOf SettingsPagePanels.BuildDrivesNetwork),
        New SettingsPageEntry("keys", "app.shortcuts", AddressOf SettingsPageKeys.Build),
        New SettingsPageEntry("bars", "view.table", AddressOf SettingsPageBars.Build),
        New SettingsPageEntry("user-commands", "app.command-line", AddressOf SettingsPageUserCommands.Build),
        New SettingsPageEntry("copy-move-delete", "action.copy", AddressOf SettingsPageOperations.BuildCopyMoveDelete),
        New SettingsPageEntry("jobs-queues", "action.run", AddressOf SettingsPageJobs.BuildJobsQueues),
        New SettingsPageEntry("history-undo", "content.history", AddressOf SettingsPageJobs.BuildHistoryUndo),
        New SettingsPageEntry("when-closes", "nav.exit", AddressOf SettingsPageJobs.BuildWhenCloses),
        New SettingsPageEntry("questions", "action.confirm", AddressOf SettingsPageOperations.BuildQuestions),
        New SettingsPageEntry("search", "action.search", AddressOf SettingsPageSearch.Build),
        New SettingsPageEntry("sort-to", "action.move", AddressOf SettingsPageSortTo.Build),
        New SettingsPageEntry("rename-presets", "action.remember-name", AddressOf SettingsPageRenamePresets.Build),
        New SettingsPageEntry("compare-sync", "action.refresh", AddressOf SettingsPageCompareSync.Build),
        New SettingsPageEntry("my-programs", "content.apps", AddressOf SettingsPagePrograms.BuildMyPrograms),
        New SettingsPageEntry("viewer", "content.document", AddressOf SettingsPageViewer.Build),
        New SettingsPageEntry("open-with", "nav.open-external", AddressOf SettingsPagePrograms.BuildOpenWith),
        New SettingsPageEntry(SettingsPageArchives.PageId, "action.archive", AddressOf SettingsPageArchives.Build),
        New SettingsPageEntry("helper-programs", "action.compare", AddressOf SettingsPagePrograms.BuildHelperPrograms),
        New SettingsPageEntry(SettingsPageAddons.PageId, "action.install", AddressOf SettingsPageAddons.Build),
        New SettingsPageEntry("startup-windows", "action.autostart", AddressOf SettingsPageAdvanced.BuildStartup),
        New SettingsPageEntry("settings-file", "action.save", AddressOf SettingsPageAdvanced.BuildSettingsFile),
        New SettingsPageEntry("total-commander", "action.import", AddressOf SettingsPageAdvanced.BuildTotalCommander),
        New SettingsPageEntry("about", "app.info", AddressOf SettingsPageAbout.Build)
    }

    ' Page timings as "kind page ms" lines, newest last (the self-test and the measurement read them).
    Friend Shared ReadOnly Timings As New List(Of String)()

    Private Shared _host As CommanderKitHost
    Private Shared _window As KitWindow
    Private Shared _owner As CommanderWindow
    Private Shared _allowClose As Boolean
    Private Shared _rehoming As Boolean
    ' FILEDO-0849: headless test mode builds KitWindow in memory without Show() or Activate().
    Friend Shared HeadlessForTest As Boolean
    Private Shared _headlessActive As Boolean
    Private Shared _headlessVisible As Boolean

    Public Shared Function PageCommandId(pageId As String) As String
        Return "settings." & pageId
    End Function

    Public Shared Function GroupOf(pageId As String) As String
        Dim line = M1Order.FirstOrDefault(Function(l) l.EndsWith("|" & pageId, StringComparison.Ordinal))
        Return If(line Is Nothing, Nothing, line.Substring(0, line.IndexOf("|"c)))
    End Function

    Public Shared Function Entry(pageId As String) As SettingsPageEntry
        Return Pages.FirstOrDefault(Function(p) p.Id = pageId)
    End Function

    ' ---- the rail ----

    Public Shared Function BuildNavTree(context As SettingsContext) As NavTree
        Dim sections As New List(Of NavSection)()
        Dim currentGroup As String = Nothing
        Dim entries As New List(Of NavEntry)()
        Dim flush = Sub()
                        If entries.Count = 0 Then Return
                        Dim id = If(String.IsNullOrEmpty(currentGroup), "page-" & DirectCast(entries(0), PageNode).Id, currentGroup)
                        Dim caption = If(String.IsNullOrEmpty(currentGroup), "", CommanderText.T("sec." & currentGroup))
                        sections.Add(New NavSection(id, caption) With {
                            .Collapsible = Not String.IsNullOrEmpty(currentGroup),
                            .InitiallyOpen = True,
                            .Entries = entries.ToArray()})
                        entries.Clear()
                    End Sub
        For Each line In M1Order
            Dim group = line.Substring(0, line.IndexOf("|"c))
            Dim pageId = line.Substring(line.IndexOf("|"c) + 1)
            If group <> currentGroup OrElse String.IsNullOrEmpty(group) Then
                flush()
                currentGroup = group
            End If
            Dim e = Entry(pageId)
            If e Is Nothing Then Continue For
            Dim pe = e
            entries.Add(New PageNode(pe.Id, CommanderText.T(pe.CaptionKey), pe.Glyph) With {
                .IdentityInk = "program.app",
                .HelpId = CommanderHelpContent.SettingsId(pe.HelpPageId),
                .Purpose = CommanderText.T(pe.PurposeKey),
                .Content = Function() CommanderSettingsTransfer.Prepare(pe.Build(context))})
        Next
        flush()
        Return New NavTree With {.Sections = sections.ToArray()}
    End Function

    ' The page ids in rail order.
    Public Shared Function RailOrder(tree As NavTree) As List(Of String)
        Return tree.Sections.SelectMany(Function(s) s.Entries).OfType(Of PageNode)().Select(Function(p) p.Id).ToList()
    End Function

    Public Shared Function CreateSpec(context As SettingsContext) As WindowSpec
        Return New WindowSpec(WindowId, Function() CommanderText.T("settings.title"), Function() BuildNavTree(context)) With {
            .Kind = WindowKind.Shell,
            .Modal = False,
            .Searchable = True,
            .CloseOnEscape = True,
            .DefaultWidth = 860,
            .DefaultHeight = 620,
            .MinWidth = 600,
            .MinHeight = 420,
            .PlacementKey = WindowId,
            .ContextKey = WindowId,
            .HelpSurface = HelpSurface
        }
    End Function

    ' ---- search over every row (the kit's search box asks the host; this walks the same rows) ----

    ' "page/row" of every row a query finds, in rail order.
    Public Shared Function FindRows(context As SettingsContext, query As String) As List(Of String)
        Dim found As New List(Of String)()
        For Each pageId In RailOrder(BuildNavTree(context))
            Dim page = Entry(pageId).Build(context)
            For Each row In AllRows(page)
                If context.Host.SearchMatches(query, row.Caption, row.Description, If(row.Keywords, Array.Empty(Of String)())) Then
                    found.Add(pageId & "/" & row.Id)
                End If
            Next
        Next
        Return found
    End Function

    ' A list page (Keys) has its settings rows above the list.
    Public Shared Function AllRows(page As PageContent) As IEnumerable(Of SettingBase)
        Dim list = TryCast(page, ListPage)
        Dim groups = If(list IsNot Nothing, list.Above, DirectCast(page, SettingsPage).Groups)
        Return If(groups, Array.Empty(Of SettingGroup)()).SelectMany(Function(g) If(g.Rows, Array.Empty(Of SettingBase)()))
    End Function

    ' ---- the one window ----

    Friend Shared Function KitHost(store As SettingsStore) As CommanderKitHost
        If _host Is Nothing Then
            _host = New CommanderKitHost(store) With {.TimingSink = AddressOf OnTiming}
        End If
        If KitApp.Host Is Nothing Then KitApp.Ensure(_host, New KitCatalog("FileDOCommander", Array.Empty(Of WindowSpec)(), Array.Empty(Of DialogScene)()))
        Return _host
    End Function

    Friend Shared ReadOnly Property Current As KitWindow
        Get
            Return _window
        End Get
    End Property

    Friend Shared ReadOnly Property IsHeadlessMode As Boolean
        Get
            Return _headlessActive
        End Get
    End Property

    Friend Shared ReadOnly Property IsOpenVisible As Boolean
        Get
            If _window Is Nothing Then Return False
            Return If(_headlessActive, _headlessVisible, _window.IsVisible)
        End Get
    End Property

    Friend Shared Sub RefreshHeadlessLayout()
        If Not _headlessActive OrElse _window Is Nothing Then Return
        LayoutHeadless(_window)
    End Sub

    Private Shared Sub LayoutHeadless(window As KitWindow)
        Dim content = TryCast(window.Content, UIElement)
        If content Is Nothing Then Return
        content.Measure(New Size(960, 640))
        content.Arrange(New Rect(0, 0, 960, 640))
        content.UpdateLayout()
    End Sub

    Friend Shared Event HeadlessNavigated As Action

    ' Opens the window, or brings the open one forward, at a page (Nothing: the page last used).
    Public Shared Function Open(owner As CommanderWindow, Optional pageId As String = Nothing,
                                Optional rowId As String = Nothing) As KitWindow
        If pageId IsNot Nothing AndAlso Entry(pageId) Is Nothing Then pageId = Nothing
        If owner IsNot _owner Then Attach(owner)
        Dim ownerHandle = New WindowInteropHelper(owner).Handle
        Dim headless = HeadlessForTest OrElse ownerHandle = IntPtr.Zero
        If _window IsNot Nothing Then
            If _headlessActive Then
                _headlessVisible = True
                If pageId IsNot Nothing Then _window.Navigate(pageId, rowId)
                RaiseEvent HeadlessNavigated()
                LayoutHeadless(_window)
                Return _window
            End If
            If Not _window.IsVisible Then _window.Show()
            If _window.WindowState = WindowState.Minimized Then _window.WindowState = WindowState.Normal
            If pageId IsNot Nothing Then _window.Navigate(pageId, rowId)
            _window.Activate()
            Return _window
        End If
        Dim h = KitHost(owner.Store)
        Dim context As New SettingsContext With {.Host = h, .Window = Function() _owner}
        _allowClose = False
        If headless Then
            _headlessActive = True
            _headlessVisible = True
            _window = New KitWindow(CreateSpec(context), h)
            _window.Navigate(If(pageId, "general"), rowId)
            LayoutHeadless(_window)
            AddHandler _window.Closing, AddressOf OnClosing
            AddHandler _window.Closed, Sub()
                                           _window = Nothing
                                           _headlessActive = False
                                           _headlessVisible = False
                                       End Sub
            Return _window
        End If
        _headlessActive = False
        _headlessVisible = False
        _window = KitApp.OpenWindow(CreateSpec(context), ownerHandle, pageId, rowId)
        AddHandler _window.Closing, AddressOf OnClosing
        AddHandler _window.Closed, Sub() _window = Nothing
        KeepOnMonitorOf(_window, owner)
        Return _window
    End Function

    Private Shared Sub Attach(owner As CommanderWindow)
        _owner = owner
        AddHandler owner.Closing, Sub()
                                      If _rehoming OrElse _owner IsNot owner Then Return
                                      _allowClose = True
                                      _window?.Close()
                                  End Sub
    End Sub

    Private Shared Sub OnClosing(sender As Object, e As ComponentModel.CancelEventArgs)
        If _allowClose Then Return
        e.Cancel = True
        If _headlessActive Then
            _headlessVisible = False
        Else
            _window.Hide()
        End If
    End Sub

    ' A language or theme choice rebuilds the Commander window; the Settings window stays, owned by the new one.
    Friend Shared Sub Rehome(fresh As CommanderWindow, closeOld As Action)
        _rehoming = True
        Try
            If _window IsNot Nothing Then
                _window.Owner = Nothing
                Dim helper As New WindowInteropHelper(_window)
                helper.Owner = IntPtr.Zero
            End If
            closeOld()
            Attach(fresh)
            If Not HeadlessForTest AndAlso Not _headlessActive Then
                fresh.Show()
                If _window IsNot Nothing Then
                    Dim helper As New WindowInteropHelper(_window)
                    helper.Owner = New WindowInteropHelper(fresh).Handle
                    _window.Activate()
                End If
            End If
        Finally
            _rehoming = False
        End Try
    End Sub

    ' Settings opened from now on read and write the given store (FILEDO-0471).
    Friend Shared Sub UseStore(store As SettingsStore)
        _host?.UseStore(store)
    End Sub

    ' Closes the window for good (the self-test, or the program ending).
    Friend Shared Sub CloseForGood()
        _allowClose = True
        _window?.Close()
        _window = Nothing
        _headlessActive = False
        _headlessVisible = False
    End Sub

    Private Shared Sub OnTiming(name As String, kind As KitTimingKind, ms As Double)
        Dim line = String.Format(Globalization.CultureInfo.InvariantCulture, "{0} {1} {2:0.0}", kind, name, ms)
        Timings.Add(line)
        If Timings.Count > 200 Then Timings.RemoveAt(0)
        Dim target = Environment.GetEnvironmentVariable(TimingFileVariable)
        If String.IsNullOrWhiteSpace(target) Then Return
        Try
            File.AppendAllText(target, line & Environment.NewLine)
        Catch
            ' The measurement's file is optional; the window works without it.
        End Try
    End Sub

    ' ---- the monitor of the Commander window ----

    <DllImport("user32.dll")>
    Private Shared Function MonitorFromWindow(hwnd As IntPtr, flags As Integer) As IntPtr
    End Function

    Private Shared Sub KeepOnMonitorOf(window As Window, owner As Window)
        Dim own = New WindowInteropHelper(owner).Handle
        Dim mine = New WindowInteropHelper(window).Handle
        If own = IntPtr.Zero OrElse mine = IntPtr.Zero Then Return
        Const nearest As Integer = 2
        If MonitorFromWindow(own, nearest) = MonitorFromWindow(mine, nearest) Then Return
        If window.WindowState = WindowState.Maximized Then window.WindowState = WindowState.Normal
        window.Left = owner.Left + Math.Max(0, (owner.ActualWidth - window.ActualWidth) / 2)
        window.Top = owner.Top + Math.Max(0, (owner.ActualHeight - window.ActualHeight) / 2)
    End Sub

End Class
