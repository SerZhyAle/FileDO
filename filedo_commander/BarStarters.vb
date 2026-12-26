Option Strict On
Option Explicit On
Option Infer On

' The bars a first start gets (FILEDO-0429): "FileDO" on Alt+1, "My programs" on Alt+2, an empty user
' bar on Alt+3 and the default bar between the panels. Captions are text keys, so they follow the
' language; an action button with no text key carries its action's name. A button of a program that is
' not installed, or of a function that has not shipped yet, is in the file and shows nowhere
' (CommandBar.Visible), so "My programs" holds what this PC has.
Public Module StarterBars

    Private ReadOnly CopyWays As String() = {"copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy"}

    Public Function Create() As List(Of CommandBar)
        Return New List(Of CommandBar) From {FileDoBar(), ProgramsBar(), UserBar(), CenterBar()}
    End Function

    Private Function FileDoBar() As CommandBar
        Dim bar As New CommandBar() With {.FileName = "filedo", .Place = BarPlace.Category, .Slot = 1, .TextKey = "bars.name.filedo"}
        Dim ways As New BarItem() With {.Type = BarItemType.SubBar, .TextKey = "bars.copyWays"}
        For Each verb In CopyWays
            ways.Items.Add(BarItem.Button(ButtonKind.FileDo, verb, caption:=verb))
        Next
        bar.Items.Add(ways)
        bar.Items.Add(BarItem.Separator())
        bar.Items.Add(BarItem.Button(ButtonKind.Action, "compare.lists", "bars.compare"))
        bar.Items.Add(BarItem.Button(ButtonKind.Action, "tool.duplicates", "bars.duplicates"))
        bar.Items.Add(BarItem.Button(ButtonKind.Action, "tool.backup", "bars.backup"))
        bar.Items.Add(BarItem.Button(ButtonKind.Action, "arc.pack", "bars.archive"))
        bar.Items.Add(BarItem.Button(ButtonKind.Action, "tool.secure", "bars.secure"))
        ' FILEDO-0433: the sample chain; its file is written with the starter bars.
        bar.Items.Add(BarItem.Button(ButtonKind.Chain, ChainFiles.SampleFile, "bars.packAndMove"))
        bar.Items.Add(BarItem.Separator())
        bar.Items.Add(BarItem.Button(ButtonKind.FileDo, "app.disk-manager_show", "bars.diskManager"))
        ' "del": the test files are removed after the check.
        bar.Items.Add(BarItem.Button(ButtonKind.Action, "drive.test", "bars.checkCard"))
        Return bar
    End Function

    Private Function ProgramsBar() As CommandBar
        Dim bar As New CommandBar() With {.FileName = "my-programs", .Place = BarPlace.Category, .Slot = 2, .TextKey = "bars.name.programs"}
        AddActions(bar, "prog.fms.open", "prog.fms.folder", "prog.doc2html.open", "prog.cyrflip.open",
                   "prog.sharemanager.open", "prog.ipmanager.open", "prog.schedule.new", "prog.schedule.monitor")
        Return bar
    End Function

    Private Function UserBar() As CommandBar
        Dim bar As New CommandBar() With {.FileName = "user", .Place = BarPlace.Category, .Slot = 3, .TextKey = "bars.name.user"}
        AddActions(bar, "files.copy", "files.move", "folder.new", "files.delete", "-",
                   "panel.swap", "app.console", "panel.explorer", "-", "app.settings")
        Return bar
    End Function

    ' What the corners hold after "basic" or "full" (FILEDO-0980); any other kind is empty corners.
    ' history, notes, lamp: what this PC can show now, so nothing appears by itself later.
    Public Function Corners(kind As String, history As Boolean, notes As Boolean, lamp As Boolean) As CornerSet
        Dim result As New CornerSet()
        Dim full = kind = "full"
        If Not full AndAlso kind <> "basic" Then Return result
        AddButtons(result.Left, CornerSet.LanguageId, CornerSet.DevicesMark, CornerSet.AdminMark)
        If full Then AddButtons(result.Left, CornerSet.NetworkMark, CornerSet.DiskMark, CornerSet.LoadMark)
        If full AndAlso lamp Then AddButtons(result.Left, CornerSet.AvailabilityMark)
        AddButtons(result.Right, CornerSet.ClipMark)
        If history Then AddButtons(result.Right, CornerSet.HistoryMark)
        AddButtons(result.Right, CornerSet.LaunchesMark, CornerSet.ClockMark)
        If full Then AddButtons(result.Right, CornerSet.JobsMark, CornerSet.UndoMark, CornerSet.ListMark)
        If full AndAlso notes Then AddButtons(result.Right, CornerSet.NotesId)
        result.SafetyOffered = True
        Return result
    End Function

    Private Sub AddButtons(items As List(Of BarItem), ParamArray ids As String())
        For Each id In ids
            items.Add(BarItem.Button(ButtonKind.Action, id))
        Next
    End Sub

    ' "-" is a separator.
    Friend Function CenterBar() As CommandBar
        Dim bar = NewCenterBar()
        AddActions(bar, "nav.back", "nav.forward", "panel.reread", "view.selectedOnly", "panel.explorer", "-",
                   "panel.swap", "panel.matchOther", "panel.matchThis", "nav.cursorToOther", "-")
        ' Its own picture here: "copy names" on this bar already has the two sheets.
        Dim copy = BarItem.Button(ButtonKind.Action, "files.copy")
        copy.Icon = "action.send-to"
        bar.Items.Add(copy)
        AddActions(bar, "files.move", "-", "compare.lists", "compare.content", "sync.folders")
        ' The icon is written in the file: an older build sharing the settings folder has no text for this
        ' key and would show the key itself.
        Dim more As New BarItem() With {.Type = BarItemType.SubBar, .TextKey = "bars.betweenPanels", .Icon = "system.split-screen"}
        For Each id In {"panel.swapTabs", "tab.cursorFolderOther", "folder.newInTarget", "files.offload",
                        "files.copyBackground", "files.copyQueue", "files.moveBackground", "files.moveQueue"}
            more.Items.Add(BarItem.Button(ButtonKind.Action, id))
        Next
        bar.Items.Add(more)
        AddActions(bar, "-", "folder.newFromCursor", "files.copyNames", "-", "arc.pack", "arc.unpack", "-", "view.quick", "find.files")
        Return bar
    End Function

    ' The centre bar of the builds before the two-panel buttons: a file still equal to it was never
    ' edited and is brought up to date (BarLibrary.UpgradeStarters).
    Friend Function FirstCenterBar() As CommandBar
        Dim bar = NewCenterBar()
        AddActions(bar, "nav.back", "nav.forward", "panel.reread", "view.selectedOnly", "panel.explorer", "-",
                   "folder.newFromCursor", "files.copyNames", "-", "arc.pack", "arc.unpack", "-", "view.quick", "find.files")
        Return bar
    End Function

    Private Function NewCenterBar() As CommandBar
        Return New CommandBar() With {.FileName = "center", .Place = BarPlace.Center, .TextKey = "bars.name.center"}
    End Function

    Private Sub AddActions(bar As CommandBar, ParamArray ids As String())
        For Each id In ids
            bar.Items.Add(If(id = "-", BarItem.Separator(), BarItem.Button(ButtonKind.Action, id)))
        Next
    End Sub

End Module
