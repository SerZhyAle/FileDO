Option Strict On
Option Explicit On
Option Infer On

' The action model (FILEDO-0402): every function of Commander is an action with a name, what it works
' on, what it runs and how it runs. One action can sit on an F-key, in a menu, in the right-click menu
' and on any key the owner picks; the command list (Ctrl+Shift+P) shows every action that fits the
' current selection. An action of a later milestone is "held": it owns its keys, does nothing and
' shows nowhere until its function ships. An M1 action whose work belongs to a later phase of M1
' (file operations FILEDO-0404, hand-offs FILEDO-0405, help FILEDO-0408) gets its handler from that
' phase through ActionRegistry.Attach; until then it runs nothing and is left out of menus and the
' command list.

' What an action works on.
Public Enum ActionTarget
    Panel   ' the panel itself - always fits
    Item    ' exactly one file or folder
    Items   ' one or more files or folders
    Folder  ' one or more folders
    File    ' one or more files (of the action's kinds, when it names some)
End Enum

' What an action runs.
Public Enum ActionRuns
    Commander       ' Commander's own function
    FileDoCommand   ' one FileDO command
    FileDoChain     ' a chain of FileDO commands
    OwnerProgram    ' a function of one of the owner's programs
    OtherProgram    ' any other program or script
End Enum

' How an action runs: at once in M1; background and queue arrive with M2.
Public Enum ActionRunMode
    Now
End Enum

Public NotInheritable Class CommanderAction
    Public ReadOnly Property Id As String
    Public ReadOnly Property Milestone As Integer
    Public ReadOnly Property Target As ActionTarget
    Public ReadOnly Property Runs As ActionRuns
    ' The FileDO command or the program it runs, when it runs one.
    Public Property Command As String
    ' The file extensions a File action fits (lower case, no dot); Nothing = any file.
    Public Property FileKinds As String()
    ' Exact or minimum selection counts when > 0 (FILEDO-0434).
    Public Property MinItems As Integer
    Public Property MaxItems As Integer
    ' True for long actions that support Start, Background and Queue through the job host (FILEDO-0434).
    Public Property CanRunAsJob As Boolean
    ' Where an OwnerProgram action appears in the right-click selection menu (FILEDO-0434).
    Public Property MenuScope As ProgramMenuScope = ProgramMenuScope.None
    ' Non-empty when two programs offer equivalent functions (for example picture.sheet, picture.compare).
    Public Property TwinKey As String = ""
    Public Property RunMode As ActionRunMode = ActionRunMode.Now
    Public Property Handler As Action(Of ActionContext)
    ' A menu shows a check mark when this answers True.
    Public Property IsChecked As Func(Of Boolean)
    ' A menu shows the item greyed when this answers False.
    Public Property IsEnabled As Func(Of Boolean)

    ' The name of an action made at run time (a user command, a bar button's key); Nothing = ActionTexts.
    Public Property Title As Func(Of String, String)
    ' True for an action that only carries a key: the command list and the Keys page leave it out.
    Public Property Hidden As Boolean
    ' Optional predicate for dynamically registered actions (such as open action add-ons, FILEDO-1532).
    Public Property CustomFit As Func(Of ActionContext, Boolean)

    Public Sub New(id As String, milestone As Integer, target As ActionTarget, runs As ActionRuns)
        Me.Id = id
        Me.Milestone = milestone
        Me.Target = target
        Me.Runs = runs
    End Sub

    ' A later milestone's action: its keys do nothing and it shows nowhere.
    Public ReadOnly Property IsHeld As Boolean
        Get
            Return Milestone > 1
        End Get
    End Property

    Public ReadOnly Property CanRun As Boolean
        Get
            Return Not IsHeld AndAlso Handler IsNot Nothing
        End Get
    End Property

    Public Function Name(Optional lang As String = Nothing) As String
        Return If(Title Is Nothing, ActionTexts.ActionName(Id, lang), Title.Invoke(lang))
    End Function

    Public Overrides Function ToString() As String
        Return Id
    End Function
End Class

' What an action is run on: the active panel's folder and its selection (the marked rows, else the
' row under the cursor; ".." is never part of it).
Public NotInheritable Class ActionContext
    Public Property Folder As String
    Public Property Items As List(Of PanelItem) = New List(Of PanelItem)()
    Public Property CursorItem As PanelItem
    Public Property Host As PanelHost
    Public Property OtherHost As PanelHost
    ' FILEDO-1524: chord that invoked the action (used by view.columns to pick slots 1..14).
    Public Property TriggerChord As KeyChord

    Public Shared Function ForSelection(folder As String, items As IEnumerable(Of PanelItem), cursor As PanelItem) As ActionContext
        Dim all = If(items, Enumerable.Empty(Of PanelItem)()).Where(Function(i) Not i.IsParent).ToList()
        Dim marked = all.Where(Function(i) i.Marked).ToList()
        Dim chosen As List(Of PanelItem)
        If marked.Count > 0 Then
            chosen = marked
        ElseIf cursor IsNot Nothing AndAlso Not cursor.IsParent Then
            chosen = New List(Of PanelItem) From {cursor}
        Else
            chosen = New List(Of PanelItem)()
        End If
        Return New ActionContext() With {.Folder = folder, .Items = chosen, .CursorItem = cursor}
    End Function

    Public ReadOnly Property Paths As List(Of String)
        Get
            Return Items.Select(Function(i) If(Not String.IsNullOrEmpty(i.FullPath), i.FullPath, IO.Path.Combine(If(Folder, ""), i.Name))).ToList()
        End Get
    End Property

    ' Whether an action can work on this selection.
    Public Function Fits(action As CommanderAction) As Boolean
        If action Is Nothing Then Return False
        If action.CustomFit IsNot Nothing AndAlso Not action.CustomFit.Invoke(Me) Then Return False
        If action.MinItems > 0 AndAlso Items.Count < action.MinItems Then Return False
        If action.MaxItems > 0 AndAlso Items.Count > action.MaxItems Then Return False
        Select Case action.Target
            Case ActionTarget.Panel
                Return True
            Case ActionTarget.Item
                Return Items.Count = 1
            Case ActionTarget.Items
                Return Items.Count >= 1
            Case ActionTarget.Folder
                ' A zip opens like a folder (Ctrl+PgDn, FILEDO-0444).
                Return Items.Count >= 1 AndAlso Items.All(Function(i) i.IsFolder OrElse (Items.Count = 1 AndAlso (Places.IsArchiveName(i.Name) OrElse SecretPlace.IsContainerName(i.Name))))
            Case ActionTarget.File
                If Items.Count = 0 OrElse Items.Any(Function(i) i.IsFolder) Then Return False
                If action.FileKinds Is Nothing Then Return True
                Return Items.All(Function(i) action.FileKinds.Contains(i.Ext.ToLowerInvariant()))
        End Select
        Return False
    End Function

    ' Whether an OwnerProgram action belongs in the right-click selection menu for this context (FILEDO-0434, FILEDO-0435).
    Public Function FitsContextMenu(action As CommanderAction) As Boolean
        If action Is Nothing Then Return False
        Select Case action.MenuScope
            Case ProgramMenuScope.Selection
                Return Fits(action)
            Case ProgramMenuScope.FolderOrEmpty
                Return (Items.Count = 0 OrElse (Items.Count = 1 AndAlso Items(0).IsFolder)) AndAlso Fits(action)
            Case ProgramMenuScope.MediaOrFolder
                If Items.Count = 0 OrElse (Items.Count = 1 AndAlso Items(0).IsFolder) Then Return Fits(action)
                If Items.Count = 1 AndAlso Not Items(0).IsFolder AndAlso action.FileKinds IsNot Nothing Then
                    Return action.FileKinds.Contains(Items(0).Ext.ToLowerInvariant()) AndAlso Fits(action)
                End If
                Return False
            Case Else
                Return False
        End Select
    End Function
End Class

Public NotInheritable Class ActionRegistry
    Private ReadOnly _byId As New Dictionary(Of String, CommanderAction)(StringComparer.Ordinal)
    Private ReadOnly _all As New List(Of CommanderAction)()

    Public ReadOnly Property All As IReadOnlyList(Of CommanderAction)
        Get
            Return _all
        End Get
    End Property

    Public Function Find(id As String) As CommanderAction
        Dim a As CommanderAction = Nothing
        If id IsNot Nothing AndAlso _byId.TryGetValue(id, a) Then Return a
        Return Nothing
    End Function

    Public Sub Add(action As CommanderAction)
        If _byId.ContainsKey(action.Id) Then Throw New ArgumentException("Action listed twice: " & action.Id)
        _byId(action.Id) = action
        _all.Add(action)
    End Sub

    ' The actions made at run time under one id prefix, made anew: the old ones go.
    Public Sub Replace(prefix As String, actions As IEnumerable(Of CommanderAction))
        For Each old In _all.Where(Function(a) a.Id.StartsWith(prefix, StringComparison.Ordinal)).ToList()
            _all.Remove(old)
            _byId.Remove(old.Id)
        Next
        For Each made In actions
            If Not _byId.ContainsKey(made.Id) Then Add(made)
        Next
    End Sub

    ' A phase that brings an action's work hands its handler in here.
    Public Sub Attach(id As String, handler As Action(Of ActionContext))
        Dim a = Find(id)
        If a Is Nothing Then Throw New ArgumentException("No action " & id)
        a.Handler = handler
    End Sub

    ' The actions the command list offers for a selection: runnable, fitting, never held.
    Public Function Fitting(context As ActionContext) As List(Of CommanderAction)
        Return _all.Where(Function(a) a.CanRun AndAlso Not a.Hidden AndAlso a.Id <> "app.commandList" AndAlso context.Fits(a) AndAlso
                                      (a.IsEnabled Is Nothing OrElse a.IsEnabled.Invoke())).ToList()
    End Function

    ' Every action Commander knows: "id|milestone|target|runs[|command]". Milestone 1 = FileDO
    ' Commander M1; 3-7 = the milestones FILEDO-0383 .. FILEDO-0387 (held until they ship).
    Friend Shared ReadOnly Table As String() = {
        "panel.other|1|Panel|Commander", "panel.swap|1|Panel|Commander", "panel.swapTabs|1|Panel|Commander",
        "nav.parent|1|Panel|Commander", "nav.root|1|Panel|Commander", "nav.first|1|Panel|Commander", "nav.into|1|Folder|Commander",
        "nav.back|1|Panel|Commander", "nav.forward|1|Panel|Commander", "nav.history|1|Panel|Commander",
        "nav.hotlist|1|Panel|Commander", "nav.driveLeft|1|Panel|Commander", "nav.driveRight|1|Panel|Commander",
        "nav.leftToCursor|1|Panel|Commander", "nav.rightToCursor|1|Panel|Commander",
        "nav.hotlist.1|1|Panel|Commander", "nav.hotlist.2|1|Panel|Commander", "nav.hotlist.3|1|Panel|Commander",
        "nav.hotlist.4|1|Panel|Commander", "nav.hotlist.5|1|Panel|Commander", "nav.hotlist.6|1|Panel|Commander",
        "nav.hotlist.7|1|Panel|Commander", "nav.hotlist.8|1|Panel|Commander", "nav.hotlist.9|1|Panel|Commander",
        "tab.new|1|Panel|Commander", "tab.newBackground|1|Panel|Commander", "tab.close|1|Panel|Commander",
        "tab.closeOthers|1|Panel|Commander", "tab.next|1|Panel|Commander", "tab.prev|1|Panel|Commander",
        "workspace.save|1|Panel|Commander", "workspace.switch|1|Panel|Commander", "workspace.previous|1|Panel|Commander",
        "workspace.manage|1|Panel|Commander", "tab.cursorFolder|1|Folder|Commander", "tab.cursorFolderOther|1|Folder|Commander", "tab.list|1|Panel|Commander",
        "panel.reread|1|Panel|Commander", "path.edit|1|Panel|Commander", "panel.size|1|Panel|Commander",
        "panel.explorer|1|Panel|Commander", "panel.selectionMenu|1|Panel|Commander", "panel.leftOnOff|1|Panel|Commander", "panel.rightOnOff|1|Panel|Commander",
        "panel.inactiveOnOff|1|Panel|Commander",
        "view.brief|1|Panel|Commander", "view.full|1|Panel|Commander", "view.toggle|1|Panel|Commander",
        "view.hidden|1|Panel|Commander", "view.stacked|1|Panel|Commander", "view.icons.none|1|Panel|Commander",
        "view.icons.standard|1|Panel|Commander", "view.icons.own|1|Panel|Commander", "view.whyColour|1|Item|Commander",
        "mark.insert|1|Panel|Commander", "mark.space|1|Panel|Commander", "mark.toCursor|1|Panel|Commander",
        "mark.mask|1|Panel|Commander", "mark.unmask|1|Panel|Commander", "mark.invert|1|Panel|Commander",
        "mark.restore|1|Panel|Commander", "mark.all|1|Panel|Commander", "mark.none|1|Panel|Commander",
        "mark.sameExt|1|Item|Commander", "mark.sameExtOff|1|Item|Commander",
        "cmdline.name|1|Item|Commander", "cmdline.path|1|Item|Commander", "cmdline.leftPath|1|Panel|Commander",
        "cmdline.rightPath|1|Panel|Commander", "cmdline.curPath|1|Panel|Commander", "cmdline.prev|1|Panel|Commander",
        "cmdline.history|1|Panel|Commander", "cmdline.launches|1|Panel|Commander", "cmdline.focus|1|Panel|Commander",
        "app.commandList|1|Panel|Commander", "app.menu|1|Panel|Commander", "app.quit|1|Panel|Commander",
        "app.fullScreen|1|Panel|Commander", "app.onTop|1|Panel|Commander", "app.minimize|1|Panel|Commander", "app.openExplorer|1|Panel|OtherProgram|explorer.exe",
        "app.openTotalCommander|1|Panel|OtherProgram|totalcmd.exe",
        "filter.quick|1|Panel|Commander", "filter.last|1|Panel|Commander",
        "sort.name|1|Panel|Commander", "sort.ext|1|Panel|Commander", "sort.date|1|Panel|Commander",
        "sort.size|1|Panel|Commander", "sort.menu|1|Panel|Commander",
        "show.all|1|Panel|Commander", "show.programs|1|Panel|Commander", "show.mask|1|Panel|Commander",
        "file.open|1|File|OtherProgram", "file.print|1|File|OtherProgram",
        "scheme.tc|1|Panel|Commander", "scheme.nc|1|Panel|Commander", "typing.scheme|1|Panel|Commander",
        "typing.filter|1|Panel|Commander", "typing.jump|1|Panel|Commander", "typing.commandline|1|Panel|Commander",
        "app.f10quits|1|Panel|Commander",
        "app.help|1|Panel|Commander",
        "file.view|1|File|Commander", "file.edit|1|File|OtherProgram",
        "files.copy|1|Items|FileDoCommand|copy", "files.move|1|Items|FileDoCommand|move",
        "files.copyBackground|1|Items|FileDoCommand|copy", "files.copyQueue|1|Items|FileDoCommand|copy",
        "files.moveBackground|1|Items|FileDoCommand|move", "files.moveQueue|1|Items|FileDoCommand|move",
        "jobs.focus|1|Panel|Commander", "jobs.queues|1|Panel|Commander",
        "window.partNext|1|Panel|Commander", "window.partPrev|1|Panel|Commander",
        "folder.new|1|Panel|FileDoCommand", "folder.newInTarget|1|Panel|FileDoCommand",
        "files.delete|1|Items|FileDoCommand|delete", "files.deleteNow|1|Items|FileDoCommand|delete",
        "files.deleteCursor|1|Item|FileDoCommand|delete", "file.rename|1|Item|FileDoCommand|move",
        "files.copyHere|1|Item|FileDoCommand|copy", "files.copyNames|1|Items|Commander", "files.copyNamesOnly|1|Items|Commander",
        "app.console|1|Panel|OtherProgram|cmd.exe", "app.powershell|1|Panel|OtherProgram|powershell.exe",
        "file.properties|1|Items|Commander", "files.attributes|1|Items|FileDoCommand", "files.dates|1|Items|FileDoCommand",
        "clip.copy|1|Items|Commander", "clip.cut|1|Items|Commander", "clip.paste|1|Panel|FileDoCommand",
        "run.undo|1|Panel|FileDoCommand|undo", "run.undoList|1|Panel|Commander",
        "tool.sizes|1|Panel|FileDoCommand|sizes", "tool.spaceMap|1|Panel|Commander", "tool.tempdir|1|Panel|FileDoCommand|tempdir", "tool.statistics|1|Panel|Commander","tool.hash|1|Items|FileDoCommand|hash",
        "tool.hashCreate|1|Items|FileDoCommand|hash", "tool.hashVerify|1|File|FileDoCommand|hash", "tool.hashCompare|1|File|FileDoCommand|hash",
        "tool.split|1|File|FileDoCommand|split", "tool.combine|1|File|FileDoCommand|combine",
        "tool.duplicates|1|Folder|FileDoCommand|check-duplicates", "tool.secure|1|Items|FileDoCommand|secure",
        "tool.unsecure|1|File|FileDoCommand|unsecure", "tool.reveal|1|File|FileDoCommand|reveal",
        "tool.wipe|1|Items|FileDoCommand|wipe", "tool.holders|1|Item|FileDoCommand|holders", "tool.unblock|1|Items|FileDoCommand|unblock", "tool.backup|1|Folder|FileDoCommand|backup",
        "files.offload|1|Items|FileDoCommand|offload", "devices.send|1|Items|Commander", "devices.publishFolder|1|Panel|Commander","drive.test|1|Panel|FileDoCommand|test",
        "drive.clean|1|Panel|FileDoCommand|clean",
        "prog.fms.open|1|File|OwnerProgram|fms", "prog.fms.folder|1|Panel|OwnerProgram|fms",
        "prog.fms.slideshow|1|Panel|OwnerProgram|fms", "prog.fms.resize|1|File|OwnerProgram|fms",
        "prog.fms.sheet|1|File|OwnerProgram|fms", "prog.fms.compare|1|File|OwnerProgram|fms",
        "prog.fms.info|1|File|OwnerProgram|fms",
        "prog.streams.play|1|File|OwnerProgram|streams", "prog.streams.record|1|Panel|OwnerProgram|streams",
        "prog.doc2html.open|1|File|OwnerProgram|doc2html", "prog.doc2html.convert|1|File|OwnerProgram|doc2html",
        "prog.doc2html.translate|1|File|OwnerProgram|doc2html", "prog.doc2html.status|1|File|OwnerProgram|doc2html",
        "prog.doc2html.viewer|1|File|OwnerProgram|doc2html", "prog.doc2html.secret|1|File|OwnerProgram|doc2html",
        "prog.cyrflip.open|1|Panel|OwnerProgram|cyrflip", "prog.cyrflip.fixLayout|1|Items|OwnerProgram|cyrflip",
        "prog.cyrflip.flipCase|1|Items|OwnerProgram|cyrflip", "prog.cyrflip.screenshot|1|Panel|OwnerProgram|cyrflip",
        "prog.cyrflip.record|1|Panel|OwnerProgram|cyrflip", "prog.cyrflip.sheet|1|File|OwnerProgram|cyrflip",
        "prog.cyrflip.compare|1|File|OwnerProgram|cyrflip", "prog.cyrflip.shrink|1|File|OwnerProgram|cyrflip",
        "prog.cyrflip.crop|1|File|OwnerProgram|cyrflip", "prog.cyrflip.findText|1|File|OwnerProgram|cyrflip",
        "prog.cyrflip.sendFile|1|File|OwnerProgram|cyrflip", "prog.cyrflip.keepAwake|1|Panel|OwnerProgram|cyrflip",
        "prog.cyrflip.history|1|Panel|OwnerProgram|cyrflip", "prog.cyrflip.notes|1|Panel|OwnerProgram|cyrflip",
        "prog.cyrflip.symbols|1|Panel|OwnerProgram|cyrflip",
        "prog.cyrflip.startup|1|Panel|OwnerProgram|cyrflip",
        "prog.sharemanager.open|1|Panel|OwnerProgram|sharemanager", "prog.sharemanager.send|1|File|OwnerProgram|sharemanager",
        "prog.sharemanager.shareFolder|1|Panel|OwnerProgram|sharemanager", "prog.sharemanager.nightlyBackup|1|Panel|OwnerProgram|sharemanager",
        "prog.sharemanager.broadcast|1|Panel|OwnerProgram|sharemanager", "prog.ipmanager.open|1|Panel|OwnerProgram|ipmanager",
        "prog.schedule.new|1|Panel|OwnerProgram|sharemanager", "prog.schedule.monitor|1|Panel|OwnerProgram|sharemanager", "mark.sameColour|1|Item|Commander", "mark.sameColourOff|1|Item|Commander",
        "menu.user|1|Panel|Commander", "file.shortcut|1|Items|Commander", "bar.focusTop|1|Panel|Commander",
        "bar.focusSide|1|Panel|Commander", "bar.menu|1|Panel|Commander",
        "bar.pinned.1|1|Panel|Commander", "bar.pinned.2|1|Panel|Commander", "bar.pinned.3|1|Panel|Commander",
        "bar.pinned.4|1|Panel|Commander", "bar.pinned.5|1|Panel|Commander", "bar.pinned.6|1|Panel|Commander",
        "bar.pinned.7|1|Panel|Commander", "bar.pinned.8|1|Panel|Commander", "bar.pinned.9|1|Panel|Commander",
        "bar.pinned.10|1|Panel|Commander", "bar.pinned.11|1|Panel|Commander", "bar.pinned.12|1|Panel|Commander",
        "files.bak|1|Items|FileDoCommand", "files.hiddenToggle|1|Items|FileDoCommand",
        "find.everything|1|Panel|OtherProgram", "file.notepad|1|Panel|OtherProgram",
        "view.selectedOnly|1|Panel|Commander", "folder.newFromCursor|1|Item|Commander",
        "bar.category.1|1|Panel|Commander", "bar.category.2|1|Panel|Commander", "bar.category.3|1|Panel|Commander",
        "bar.category.4|1|Panel|Commander", "bar.category.5|1|Panel|Commander", "view.centerBar|1|Panel|Commander",
        "view.barLargeIcons|1|Panel|Commander", "bar.newChain|1|Panel|Commander",
        "view.corners|1|Panel|Commander", "window.nextLanguage|1|Panel|Commander",
        "file.viewByName|1|Panel|Commander", "file.newText|1|Panel|Commander", "file.viewAlt|1|File|Commander",
        "file.editAlt|1|File|Commander", "view.quick|1|Panel|Commander", "view.quickWindow|1|Panel|Commander",
        "find.files|1|Panel|Commander", "find.filesApart|1|Panel|Commander", "view.branch|1|Panel|Commander",
        "view.branchSelected|1|Folder|Commander", "view.thumbnails|1|Panel|Commander",
        "arc.pack|1|Items|FileDoCommand|archive", "arc.packMove|1|Items|FileDoCommand|archive", "arc.unpack|1|File|FileDoCommand|archive",
        "arc.test|1|File|FileDoCommand|archive", "arc.pack7z|5|Items|OwnerProgram", "arc.unpackHere|1|File|FileDoCommand|archive",
        "files.multiRename|1|Items|Commander", "compare.lists|1|Panel|Commander", "sync.folders|1|Panel|Commander",
        "panel.matchOther|1|Panel|Commander", "panel.matchThis|1|Panel|Commander", "nav.cursorToOther|1|Panel|Commander",
        "compare.content|1|Panel|FileDoCommand|compare",
        "view.tree|1|Panel|Commander", "sort.mode|1|Panel|Commander",
        "view.columns|1|Panel|Commander", "view.columnMenu|1|Panel|Commander", "view.comments|1|Panel|Commander"
    }

    Public Shared Function Create() As ActionRegistry
        Dim registry As New ActionRegistry()
        For Each row In Table
            Dim f = row.Split("|"c)
            Dim a As New CommanderAction(f(0), Integer.Parse(f(1), Globalization.CultureInfo.InvariantCulture),
                                         CType([Enum].Parse(GetType(ActionTarget), f(2)), ActionTarget),
                                         CType([Enum].Parse(GetType(ActionRuns), f(3)), ActionRuns))
            If f.Length > 4 Then a.Command = f(4)
            If a.Id = "prog.fms.open" Then a.FileKinds = ProgramFinder.MediaKinds
            If a.Id = "prog.doc2html.open" Then a.FileKinds = ProgramFinder.DocumentKinds
            registry.Add(a)
        Next
        For Each spec In ProgramFinder.AllFunctionSpecs()
            Dim action = registry.Find(spec.ActionId)
            If action Is Nothing Then Continue For
            If String.IsNullOrEmpty(action.Command) Then action.Command = spec.ProgramKey
            action.FileKinds = spec.FileKinds
            action.MinItems = spec.MinItems
            action.MaxItems = spec.MaxItems
            action.CanRunAsJob = spec.CanRunAsJob
            action.MenuScope = spec.MenuScope
            action.TwinKey = spec.TwinKey
        Next
        ' FILEDO-0465: "Settings.." and one command per Settings page (no default key).
        registry.Add(New CommanderAction("app.settings", 1, ActionTarget.Panel, ActionRuns.Commander))
        registry.Add(New CommanderAction("app.restartAdmin", 1, ActionTarget.Panel, ActionRuns.Commander))
        For Each page In CommanderSettings.Pages
            registry.Add(New CommanderAction(CommanderSettings.PageCommandId(page.Id), 1, ActionTarget.Panel, ActionRuns.Commander))
        Next
        Return registry
    End Function
End Class
