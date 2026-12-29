Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows.Media
Imports Sza.UiKit.Glyphs

' The pictures of the built-in bar buttons (FILEDO-0576). A bar button is an icon with no caption and its
' full name (plus its key) in the tooltip. Every picture is a vendored catalog glyph (assets/glyphs, the
' ids are listed in assets/sync-icon-glyphs.ps1), found by what the button runs. A button the owner
' gave an icon file keeps that file (CommanderWindow.MakeBarButton asks the file first); a button the
' owner named with an icon id gets that glyph; a button this table does not know keeps its own caption.
Public Module BarGlyphs

    ' Action id -> glyph id.
    Private ReadOnly ByAction As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"nav.back", "nav.back"}, {"nav.forward", "nav.forward"}, {"panel.reread", "action.refresh"},
        {"view.selectedOnly", "action.filter"}, {"panel.explorer", "nav.open-external"},
        {"folder.newFromCursor", "action.create-folder"}, {"files.copyNames", "action.copy"},
        {"arc.pack", "action.archive"}, {"arc.unpack", "action.unarchive"}, {"view.quick", "media.zoom-in"},
        {"find.files", "action.search"},
        {"files.copy", "action.copy"}, {"files.move", "action.move"}, {"folder.new", "action.create-folder"},
        {"files.delete", "action.delete"}, {"panel.swap", "action.swap"}, {"app.console", "app.command-line"},
        {"panel.matchOther", "content.folder"}, {"panel.matchThis", "action.import"}, {"nav.cursorToOther", "nav.go-to"},
        {"compare.content", "action.verify"}, {"sync.folders", "action.sync"},
        {"app.settings", "app.settings"}, {"app.fullScreen", "media.fullscreen"}, {"app.minimize", "nav.minimize"},
        {"app.onTop", "view.always-on-top"},
        {"compare.lists", "action.compare"}, {"tool.duplicates", "action.find-duplicates"},
        {"tool.backup", "action.export"}, {"tool.secure", "action.secure"},
        {"drive.test", "feature.capacity-test"},
        {"prog.fms.open", "content.image"}, {"prog.fms.folder", "source.camera-photos"},
        {"prog.fms.slideshow", "app.tour"}, {"prog.fms.resize", "action.image-to-file"},
        {"prog.fms.sheet", "view.table"}, {"prog.fms.compare", "action.compare"},
        {"prog.fms.info", "app.info"},
        {"prog.streams.play", "action.run"}, {"prog.streams.record", "action.save"},
        {"prog.doc2html.open", "content.document"}, {"prog.doc2html.convert", "content.document"},
        {"prog.doc2html.translate", "content.document"}, {"prog.doc2html.status", "nav.go-to"},
        {"prog.doc2html.viewer", "nav.open-external"}, {"prog.doc2html.secret", "content.secret-file"},
        {"prog.cyrflip.open", "action.convert-layout"}, {"prog.cyrflip.fixLayout", "action.convert-layout"},
        {"prog.cyrflip.flipCase", "action.convert-layout"}, {"prog.cyrflip.screenshot", "source.camera-photos"},
        {"prog.cyrflip.record", "action.save"}, {"prog.cyrflip.sheet", "view.table"},
        {"prog.cyrflip.compare", "action.compare"}, {"prog.cyrflip.shrink", "action.image-to-file"},
        {"prog.cyrflip.crop", "action.image-to-file"}, {"prog.cyrflip.findText", "action.search"},
        {"prog.cyrflip.sendFile", "action.share"}, {"prog.cyrflip.keepAwake", "content.time"},
        {"prog.cyrflip.history", "content.time"}, {"prog.cyrflip.notes", "action.save"},
        {"prog.cyrflip.symbols", "action.convert-layout"}, {"prog.cyrflip.startup", "action.autostart"},
        {"prog.sharemanager.open", "action.share"}, {"prog.sharemanager.send", "action.share"},
        {"prog.sharemanager.shareFolder", "source.network-folder"}, {"prog.sharemanager.nightlyBackup", "app.schedule"},
        {"prog.sharemanager.broadcast", "action.run"}, {"prog.ipmanager.open", "system.ethernet"},
        {"prog.schedule.new", "app.schedule"}, {"prog.schedule.monitor", "content.time"}}

    ' FileDO command id -> glyph id.
    Private ReadOnly ByFileDo As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"compare", "action.compare"}, {"check-duplicates", "action.find-duplicates"}, {"backup", "action.export"},
        {"archive", "action.archive"}, {"secure", "action.secure"}, {"app.disk-manager_show", "content.disk-container"},
        {"test", "feature.capacity-test"}}

    ' Text key of a sub-bar or of a button -> glyph id.
    Private ReadOnly ByTextKey As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"bars.copyWays", "action.copy"}, {"bars.packAndMove", "action.move"}, {"bars.scenarios", "content.apps"}}

    Public Const DropDownGlyph As String = "nav.dropdown"

    Private ReadOnly Cache As New Dictionary(Of String, Geometry)(StringComparer.Ordinal)

    ' Every glyph id the table maps to, for the self-test.
    Friend Function MappedIds() As List(Of String)
        Return ByAction.Values.Concat(ByFileDo.Values).Concat(ByTextKey.Values).Concat({DropDownGlyph}).Distinct().ToList()
    End Function

    ' The glyph id the owner wrote in the button's icon field (an icon file path or resource spec is not one); "" = none.
    Friend Function OwnGlyphId(item As BarItem) As String
        If item Is Nothing OrElse String.IsNullOrWhiteSpace(item.Icon) Then Return ""
        Dim text = item.Icon.Trim()
        Return If(IO.Path.IsPathRooted(text) OrElse text.IndexOfAny({"\"c, "/"c, "%"c, ","c}) >= 0, "", text)
    End Function

    ' The glyph id the table gives a built-in button (the text key of a sub-bar, the action, the FileDO
    ' command); Nothing = the table does not know it and its caption is shown.
    Friend Function BuiltInGlyphId(item As BarItem) As String
        If item Is Nothing Then Return Nothing
        Dim found As String = Nothing
        If item.TextKey.Length > 0 AndAlso ByTextKey.TryGetValue(item.TextKey, found) Then Return found
        If item.Type <> BarItemType.Button OrElse item.Run Is Nothing Then Return Nothing
        Select Case item.Run.Kind
            Case ButtonKind.Action
                If ByAction.TryGetValue(item.Run.Target, found) Then Return found
            Case ButtonKind.FileDo
                If ByFileDo.TryGetValue(item.Run.Target, found) Then Return found
        End Select
        Return Nothing
    End Function

    ' The drawing of a catalog glyph (cached); Nothing = the catalog has no such id.
    Friend Function Find(store As SettingsStore, id As String) As Geometry
        If String.IsNullOrWhiteSpace(id) Then Return Nothing
        SyncLock Cache
            Dim geometry As Geometry = Nothing
            If Cache.TryGetValue(id, geometry) Then Return geometry
            Try
                Using host As New CommanderKitHost(store)
                    geometry = New GlyphCatalog(host).Find(id)
                End Using
                If geometry IsNot Nothing AndAlso geometry.CanFreeze Then geometry.Freeze()
            Catch
                geometry = Nothing
            End Try
            Cache(id) = geometry
            Return geometry
        End SyncLock
    End Function

End Module
