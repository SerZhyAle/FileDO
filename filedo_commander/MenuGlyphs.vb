Option Strict On
Option Explicit On
Option Infer On

' Shared icon mapping for FileDO Commander menus (FILEDO-1596): top-level menu bar captions,
' semantic group submenus, adaptive range chunks, look.schemes, and action ids. Every id is a
' vendored catalog glyph (assets/glyphs, declared in assets/sync-icon-glyphs.ps1). Kept separate
' from BarGlyphs.ByAction so button-bar distinctness rules (SelfTestBars) stay untouched.
Public Module MenuGlyphs

    Public Const DefaultRangeGlyph As String = "nav.contents"
    Public Const SchemesMenuGlyph As String = "app.colour"

    Private ReadOnly ByTopMenu As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"menu.files", "content.folder"},
        {"menu.mark", "action.confirm"},
        {"menu.commands", "app.command-line"},
        {"menu.show", "view.list"},
        {"menu.configuration", "app.settings"},
        {"menu.options", "app.settings"},
        {"menu.left", "nav.back"},
        {"menu.right", "nav.forward"}
    }

    Private ReadOnly ByGroup As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"look.schemes", SchemesMenuGlyph},
        {"menu.group.openEdit", "action.edit"},
        {"menu.group.copyCreate", "action.copy"},
        {"menu.group.backgroundQueue", "feature.transfer-queue"},
        {"menu.group.deleteKeep", "action.delete"},
        {"menu.group.archives", "action.archive"},
        {"menu.group.propertiesNames", "action.adjust"},
        {"menu.group.programsSend", "action.send-to"},
        {"menu.group.select", "action.select-all"},
        {"menu.group.selectByAttr", "content.checklist"},
        {"menu.group.clipboard", "feature.clipboard-history"},
        {"menu.group.attrClipboard", "feature.clipboard-history"},
        {"menu.group.placesInfo", "source.local"},
        {"menu.group.navigation", "nav.go-to"},
        {"menu.group.betweenPanels", "system.split-screen"},
        {"menu.group.tools", "action.verify"},
        {"menu.group.tabs", "nav.contents"},
        {"menu.group.terminals", "app.command-line"},
        {"menu.group.programsSchedules", "app.schedule"},
        {"menu.group.jobsWindow", "feature.transfer-queue"},
        {"menu.group.programFunctions", "content.apps"},
        {"menu.group.fms", "content.image"},
        {"menu.group.streams", "media.play"},
        {"menu.group.doc2html", "content.document"},
        {"menu.group.cyrflipScreen", "system.screenshot"},
        {"menu.group.cyrflipFiles", "action.convert-layout"},
        {"menu.group.shareManager", "action.share"},
        {"menu.group.viewMode", "view.list"},
        {"menu.group.sort", "action.sort"},
        {"menu.group.filterShow", "action.filter"},
        {"menu.group.panelsBars", "system.split-screen"},
        {"menu.group.iconsColour", "app.colour"},
        {"menu.group.keyScheme", "app.shortcuts"},
        {"menu.group.typing", "action.text-settings"},
        {"menu.group.schemesClassic", "app.theme"},
        {"menu.group.schemesModern", "app.colour"},
        {"menu.group.schemesUser", "source.favorites"},
        {"menu.group.colorsStandard", "app.colour"},
        {"menu.group.colorsBright", "app.colour"},
        {"menu.group.driveTools", "source.removable"},
        {"menu.group.places", "source.local"},
        {"menu.group.network", "system.local-network"},
        {"menu.group.deviceShare", "content.devices"},
        {"menu.group.sharedFolders", "feature.publishing"},
        {"menu.group.disksMounted", "content.disk-container"},
        {"menu.group.disksUnmounted", "content.disk-container"},
        {"menu.group.userCommands", "app.command-line"},
        {"menu.group.helperPrograms", "content.apps"},
        {"menu.group.recentFolders", "source.recent"},
        {"menu.group.savedLists", "source.favorites"},
        {"menu.group.manage", "app.settings"},
        {"menu.group.bars", "view.grid"},
        {"menu.group.plainRange", DefaultRangeGlyph},
        {"menu.group.itemsRange", DefaultRangeGlyph}
    }

    Private ReadOnly ByAction As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"file.open", "nav.open-external"},
        {"file.view", "view.as-text"},
        {"file.viewAlt", "view.as-text"},
        {"file.viewByName", "view.as-text"},
        {"file.edit", "action.edit"},
        {"file.editAlt", "action.edit"},
        {"file.notepad", "content.note"},
        {"file.newText", "action.create-note"},
        {"file.rename", "action.rename"},
        {"file.properties", "app.info"},
        {"file.print", "action.print"},
        {"file.shortcut", "action.create-shortcut"},
        {"files.copy", "action.copy"},
        {"files.move", "action.move"},
        {"files.copyHere", "action.copy"},
        {"files.copyBackground", "feature.transfer-queue"},
        {"files.copyQueue", "feature.transfer-queue"},
        {"files.moveBackground", "feature.transfer-queue"},
        {"files.moveQueue", "feature.transfer-queue"},
        {"files.delete", "action.delete"},
        {"files.deleteNow", "action.clear-all"},
        {"files.deleteCursor", "action.delete"},
        {"files.bak", "action.save"},
        {"files.multiRename", "action.find-replace"},
        {"files.hiddenToggle", "source.hidden"},
        {"files.attributes", "action.adjust"},
        {"files.dates", "system.calendar"},
        {"files.copyNames", "action.copy"},
        {"files.copyNamesOnly", "action.copy"},
        {"files.offload", "action.upload"},
        {"folder.new", "action.create-folder"},
        {"folder.newFromCursor", "action.create-folder"},
        {"folder.newInTarget", "action.create-folder"},
        {"arc.pack", "action.archive"},
        {"arc.pack7z", "action.archive"},
        {"arc.packMove", "action.archive"},
        {"arc.unpack", "action.unarchive"},
        {"arc.unpackHere", "action.unarchive"},
        {"arc.test", "action.verify"},
        {"mark.mask", "content.checklist"},
        {"mark.unmask", "action.deselect-all"},
        {"mark.all", "action.select-all"},
        {"mark.none", "action.deselect-all"},
        {"mark.invert", "action.swap"},
        {"mark.restore", "action.undo"},
        {"mark.toCursor", "content.checklist"},
        {"mark.insert", "content.checklist"},
        {"mark.space", "content.checklist"},
        {"mark.sameExt", "action.filter"},
        {"mark.sameExtOff", "action.deselect-all"},
        {"mark.sameColour", "app.colour"},
        {"mark.sameColourOff", "action.deselect-all"},
        {"clip.copy", "action.copy"},
        {"clip.cut", "action.cut"},
        {"clip.paste", "action.paste"},
        {"nav.hotlist", "action.pin"},
        {"nav.history", "source.recent"},
        {"nav.first", "nav.scroll-top"},
        {"nav.parent", "nav.scroll-top"},
        {"nav.into", "nav.go-to"},
        {"nav.root", "device.computer"},
        {"nav.back", "nav.back"},
        {"nav.forward", "nav.forward"},
        {"nav.leftToCursor", "nav.back"},
        {"nav.rightToCursor", "nav.forward"},
        {"nav.driveLeft", "system.storage"},
        {"nav.driveRight", "system.storage"},
        {"nav.cursorToOther", "nav.go-to"},
        {"panel.size", "content.free-space"},
        {"panel.explorer", "nav.open-external"},
        {"panel.selectionMenu", "feature.selection-menu"},
        {"panel.swap", "action.swap"},
        {"panel.swapTabs", "action.swap"},
        {"panel.other", "action.swap"},
        {"panel.matchOther", "content.folder"},
        {"panel.matchThis", "action.import"},
        {"panel.reread", "action.refresh"},
        {"panel.leftOnOff", "system.split-screen"},
        {"panel.rightOnOff", "system.split-screen"},
        {"panel.inactiveOnOff", "system.split-screen"},
        {"compare.lists", "action.compare"},
        {"compare.content", "action.verify"},
        {"sync.folders", "action.sync"},
        {"tool.duplicates", "action.find-duplicates"},
        {"tool.secure", "action.secure"},
        {"tool.unsecure", "action.unsecure"},
        {"tool.reveal", "action.reveal"},
        {"tool.wipe", "action.wipe"},
        {"tool.backup", "action.export"},
        {"tool.sizes", "content.free-space"},
        {"tool.spaceMap", "content.free-space"},
        {"tool.tempdir", "action.clear-all"},
        {"tool.statistics", "content.chart"},
        {"tool.hash", "action.verify"},
        {"tool.hashCreate", "action.add"},
        {"tool.hashVerify", "action.verify"},
        {"tool.hashCompare", "action.compare"},
        {"tool.split", "system.split-screen"},
        {"tool.combine", "action.import"},
        {"tool.holders", "system.hardware"},
        {"tool.unblock", "status.locked"},
        {"drive.test", "feature.capacity-test"},
        {"drive.clean", "source.removable"},
        {"find.files", "action.search"},
        {"find.filesApart", "action.search"},
        {"find.everything", "action.search"},
        {"devices.send", "action.send-to"},
        {"devices.publishFolder", "feature.publishing"},
        {"tab.new", "action.add"},
        {"tab.newBackground", "action.add"},
        {"tab.close", "nav.close"},
        {"tab.closeOthers", "action.clear-all"},
        {"tab.next", "nav.page-down"},
        {"tab.prev", "nav.page-up"},
        {"tab.cursorFolder", "action.add"},
        {"tab.cursorFolderOther", "action.add"},
        {"tab.list", "nav.contents"},
        {"workspace.switch", "source.favorites"},
        {"workspace.previous", "nav.back"},
        {"workspace.save", "action.save"},
        {"workspace.manage", "app.settings"},
        {"path.edit", "action.edit"},
        {"cmdline.focus", "app.command-line"},
        {"cmdline.history", "source.recent"},
        {"cmdline.launches", "content.diagnostic-logs"},
        {"cmdline.name", "action.copy"},
        {"cmdline.path", "action.copy"},
        {"cmdline.leftPath", "content.folder"},
        {"cmdline.rightPath", "content.folder"},
        {"cmdline.curPath", "content.folder"},
        {"cmdline.prev", "source.recent"},
        {"app.console", "app.command-line"},
        {"app.powershell", "app.developer"},
        {"app.openExplorer", "nav.open-external"},
        {"app.openTotalCommander", "nav.open-external"},
        {"app.commandList", "app.shortcut-overview"},
        {"app.menu", "nav.menu"},
        {"app.help", "app.help"},
        {"app.quit", "nav.exit"},
        {"app.settings", "app.settings"},
        {"app.restartAdmin", "feature.remote-admin"},
        {"app.fullScreen", "media.fullscreen"},
        {"app.onTop", "view.always-on-top"},
        {"app.minimize", "nav.minimize"},
        {"app.f10quits", "nav.exit"},
        {"run.undo", "action.undo"},
        {"run.undoList", "content.diagnostic-logs"},
        {"bar.newChain", "action.add"},
        {"bar.focusTop", "view.grid"},
        {"bar.focusSide", "view.grid"},
        {"bar.menu", "nav.menu"},
        {"menu.user", "app.command-line"},
        {"jobs.queues", "feature.transfer-queue"},
        {"jobs.focus", "feature.transfer-queue"},
        {"window.partNext", "nav.page-down"},
        {"window.partPrev", "nav.page-up"},
        {"window.nextLanguage", "app.language"},
        {"view.brief", "view.compact"},
        {"view.full", "view.table"},
        {"view.toggle", "view.fit-screen"},
        {"view.columnMenu", "view.table"},
        {"view.columns", "view.table"},
        {"view.comments", "content.note"},
        {"view.tree", "nav.contents"},
        {"view.branch", "nav.contents"},
        {"view.branchSelected", "nav.contents"},
        {"view.quick", "media.zoom-in"},
        {"view.quickWindow", "media.picture-in-picture"},
        {"view.thumbnails", "view.grid"},
        {"view.selectedOnly", "action.filter"},
        {"view.hidden", "action.unhide"},
        {"view.stacked", "system.split-screen"},
        {"view.centerBar", "view.fit-screen"},
        {"view.barLargeIcons", "media.zoom-in"},
        {"view.corners", "view.compact"},
        {"view.icons.none", "action.cancel"},
        {"view.icons.standard", "view.grid"},
        {"view.icons.own", "content.image"},
        {"view.whyColour", "app.colour"},
        {"sort.name", "action.sort"},
        {"sort.ext", "action.sort"},
        {"sort.date", "system.calendar"},
        {"sort.size", "action.sort"},
        {"sort.menu", "action.sort"},
        {"sort.mode", "action.sort"},
        {"show.all", "view.list"},
        {"show.programs", "content.apps"},
        {"show.mask", "action.filter"},
        {"filter.quick", "action.search"},
        {"filter.last", "source.recent"},
        {"scheme.tc", "app.behavior"},
        {"scheme.nc", "app.behavior"},
        {"typing.scheme", "action.text-settings"},
        {"typing.filter", "action.filter"},
        {"typing.jump", "nav.go-to"},
        {"typing.commandline", "app.command-line"},
        {"prog.fms.open", "content.image"},
        {"prog.fms.folder", "source.camera-photos"},
        {"prog.fms.slideshow", "media.slideshow"},
        {"prog.fms.resize", "action.compress"},
        {"prog.fms.sheet", "view.table"},
        {"prog.fms.compare", "action.compare"},
        {"prog.fms.info", "app.info"},
        {"prog.streams.play", "media.play"},
        {"prog.streams.record", "media.record"},
        {"prog.doc2html.open", "content.document"},
        {"prog.doc2html.convert", "action.convert"},
        {"prog.doc2html.translate", "action.translate"},
        {"prog.doc2html.status", "nav.go-to"},
        {"prog.doc2html.viewer", "nav.open-external"},
        {"prog.doc2html.secret", "content.secret-file"},
        {"prog.cyrflip.open", "action.convert-layout"},
        {"prog.cyrflip.fixLayout", "action.convert-layout"},
        {"prog.cyrflip.flipCase", "action.fix-case"},
        {"prog.cyrflip.screenshot", "system.screenshot"},
        {"prog.cyrflip.record", "system.screen-record"},
        {"prog.cyrflip.sheet", "view.table"},
        {"prog.cyrflip.compare", "action.compare"},
        {"prog.cyrflip.shrink", "action.compress"},
        {"prog.cyrflip.crop", "action.crop"},
        {"prog.cyrflip.findText", "action.extract-text"},
        {"prog.cyrflip.sendFile", "action.send-to"},
        {"prog.cyrflip.keepAwake", "feature.keep-awake"},
        {"prog.cyrflip.history", "feature.clipboard-history"},
        {"prog.cyrflip.notes", "content.note"},
        {"prog.cyrflip.symbols", "feature.symbols"},
        {"prog.cyrflip.startup", "action.autostart"},
        {"prog.sharemanager.open", "action.share"},
        {"prog.sharemanager.send", "action.send-to"},
        {"prog.sharemanager.shareFolder", "source.network-folder"},
        {"prog.sharemanager.nightlyBackup", "app.schedule"},
        {"prog.sharemanager.broadcast", "feature.live-broadcast"},
        {"prog.ipmanager.open", "system.ethernet"},
        {"prog.schedule.new", "app.schedule"},
        {"prog.schedule.monitor", "content.time"}
    }

    Private ReadOnly ByRole As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"ctx.file", "content.folder"},
        {"ctx.select", "action.select-all"},
        {"ctx.tools", "action.verify"},
        {"ctx.programs", "content.apps"},
        {"ctx.assistant", "system.assistant"},
        {"ctx.send", "action.send-to"},
        {"ctx.publish", "feature.publishing"},
        {"ctx.addons", "content.apps"},
        {"ctx.workingList", "content.checklist"},
        {"ctx.explorer", "nav.open-external"},
        {"wl.openFolder", "content.folder"},
        {"wl.remove", "action.remove"},
        {"wl.save", "action.save"},
        {"wl.saveAs", "action.save"},
        {"wl.load", "action.choose-file"},
        {"wl.clear", "action.clear-all"},
        {"wl.savedItem", "source.favorites"},
        {"drive.bar", "system.storage"},
        {"drive.eject", "action.unmount-disk"},
        {"place.disks", "content.disk-container"},
        {"place.received", "action.import"},
        {"place.devices", "system.local-network"},
        {"place.connect", "device.computer"},
        {"place.addon", "content.apps"},
        {"place.sharemanager", "action.share"},
        {"tab.item", "content.folder"},
        {"hotlist.folder", "content.folder"},
        {"hotlist.submenu", "source.favorites"},
        {"hotlist.add", "action.add"},
        {"hotlist.pin", "action.pin"},
        {"hotlist.edit", "action.edit"},
        {"history.folder", "content.folder"},
        {"history.frequent", "source.favorites"},
        {"history.all", "content.history"},
        {"cmd.history", "app.command-line"},
        {"scheme.item", "app.colour"},
        {"scheme.userFolder", "content.folder"},
        {"scheme.reload", "action.refresh"},
        {"exch.devices", "source.exchange-server"},
        {"exch.signIn", "nav.go-to"},
        {"exch.signOut", "nav.exit"},
        {"exch.open", "nav.open-external"},
        {"exch.folder", "source.network-folder"},
        {"exch.folderLocked", "status.locked"},
        {"exch.send", "action.send-to"},
        {"exch.commands", "app.command-line"},
        {"exch.clipSend", "action.upload"},
        {"exch.clipTake", "action.paste"},
        {"exch.externalControl", "feature.remote-admin"},
        {"exch.drive", "action.upload"},
        {"ucmd.own", "app.command-line"},
        {"ucmd.helper", "content.apps"},
        {"bar.entry", "view.grid"},
        {"bar.addApp", "action.choose-file"},
        {"bar.addFolder", "action.choose-folder"},
        {"bar.edit", "app.settings"},
        {"bar.importTc", "action.import"},
        {"bar.editButton", "action.edit"},
        {"bar.moveLeft", "nav.back"},
        {"bar.moveRight", "nav.forward"},
        {"bar.insertSep", "action.add"},
        {"bar.duplicate", "action.copy"},
        {"bar.remove", "action.delete"},
        {"bar.newBar", "action.add"},
        {"bar.renameBar", "action.rename"},
        {"bar.deleteBar", "action.delete"},
        {"bar.resetCenter", "action.reset"},
        {"col.view", "view.table"},
        {"col.more", "nav.more"},
        {"col.reset", "action.reset"},
        {"launch.item", "action.run"},
        {"launch.scenario", "content.apps"},
        {"launch.all", "content.diagnostic-logs"},
        {"vd.mount", "action.mount-disk"},
        {"vd.unmount", "action.unmount-disk"},
        {"vd.open", "content.folder"},
        {"fileDo.window", "content.apps"},
        {"fileDo.disks", "content.disk-container"}
    }

    Friend Function ForTopMenu(menuKey As String) As String
        If String.IsNullOrEmpty(menuKey) Then Return Nothing
        Dim found As String = Nothing
        Return If(ByTopMenu.TryGetValue(menuKey, found), found, Nothing)
    End Function

    Friend Function ForGroup(groupKey As String) As String
        If String.IsNullOrEmpty(groupKey) Then Return Nothing
        Dim found As String = Nothing
        Return If(ByGroup.TryGetValue(groupKey, found), found, Nothing)
    End Function

    Friend Function ForRole(roleKey As String) As String
        If String.IsNullOrEmpty(roleKey) Then Return Nothing
        Dim found As String = Nothing
        Return If(ByRole.TryGetValue(roleKey, found), found, Nothing)
    End Function

    Friend Function ForDriveType(kind As IO.DriveType) As String
        Select Case kind
            Case IO.DriveType.Removable
                Return "source.removable"
            Case IO.DriveType.Network
                Return "source.network-folder"
            Case IO.DriveType.CDRom, IO.DriveType.Ram
                Return "system.hardware"
            Case IO.DriveType.Fixed
                Return "system.storage"
            Case Else
                Return "source.local"
        End Select
    End Function

    Friend Function ForDeviceProduct(product As String) As String
        If Not String.IsNullOrEmpty(product) Then
            If product.IndexOf("android", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("phone", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("mobile", StringComparison.OrdinalIgnoreCase) >= 0 Then
                Return "device.phone"
            End If
            If product.IndexOf("windows", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("desktop", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("pc", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("commander", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("filedo", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("linux", StringComparison.OrdinalIgnoreCase) >= 0 OrElse
               product.IndexOf("mac", StringComparison.OrdinalIgnoreCase) >= 0 Then
                Return "device.computer"
            End If
        End If
        Return "content.devices"
    End Function

    Friend Function ForBarItem(item As BarItem) As String
        If item Is Nothing Then Return "action.run"
        Dim builtIn = BarGlyphs.BuiltInGlyphId(item)
        If Not String.IsNullOrWhiteSpace(builtIn) Then Return builtIn
        If item.Type = BarItemType.SubBar Then Return "view.grid"
        If item.Run IsNot Nothing Then
            Select Case item.Run.Kind
                Case ButtonKind.Action, ButtonKind.ProgramFunction
                    Dim g = ForAction(item.Run.Target)
                    If Not String.IsNullOrWhiteSpace(g) Then Return g
                Case ButtonKind.Folder
                    Return "content.folder"
                Case ButtonKind.Program
                    Return "content.apps"
                Case ButtonKind.UserCommand, ButtonKind.FileDo, ButtonKind.Chain
                    Return "app.command-line"
            End Select
        End If
        Return "action.run"
    End Function

    Friend Function ForAction(actionId As String) As String
        If String.IsNullOrEmpty(actionId) Then Return Nothing
        Dim found As String = Nothing
        If ByAction.TryGetValue(actionId, found) Then Return found
        If actionId.StartsWith("nav.hotlist.", StringComparison.Ordinal) OrElse
           actionId.StartsWith("bar.pinned.", StringComparison.Ordinal) Then Return "action.pin"
        If actionId.StartsWith("bar.category.", StringComparison.Ordinal) Then Return "view.grid"
        If actionId.StartsWith("settings.", StringComparison.Ordinal) Then Return "app.settings"
        Return Nothing
    End Function

    Friend Function MappedIds() As List(Of String)
        Return ByTopMenu.Values.Concat(ByGroup.Values).Concat(ByAction.Values).Concat(ByRole.Values).Concat({
            DefaultRangeGlyph, SchemesMenuGlyph,
            "system.storage", "source.removable", "source.network-folder", "system.hardware", "source.local",
            "device.phone", "device.computer", "content.devices", "action.run"
        }).Distinct(StringComparer.Ordinal).ToList()
    End Function

End Module
