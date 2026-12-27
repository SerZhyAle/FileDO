Option Strict On
Option Explicit On
Option Infer On

' One set of IDs and anchors for the Commander routes and the FileDO help renderer.
Friend Module CommanderHelpContent
    Friend Const Main As String = "commander"
    Friend Const CopyMove As String = "commander-copy-move"
    Friend Const NewFolder As String = "commander-new-folder"
    Friend Const Delete As String = "commander-delete"
    Friend Const Attributes As String = "commander-attributes"
    Friend Const Dates As String = "commander-dates"
    Friend Const CommandList As String = "commander-command-list"
    Friend Const CommandLine As String = "commander-command-line"
    Friend Const Settings As String = "commander-settings"
    Friend Const Viewer As String = "commander-viewer"
    Friend Const QuickView As String = "commander-quick-view"
    Friend Const Search As String = "commander-search"
    Friend Const FirstStart As String = "commander-first-start"
    ' FILEDO-0425: the pages of the jobs surfaces and of FileDO's tools.
    Friend Const JobsStrip As String = "commander-jobs-strip"
    Friend Const JobDetails As String = "commander-job-details"
    Friend Const JobProgress As String = "commander-job-progress"
    Friend Const Queues As String = "commander-queues"
    Friend Const Clashes As String = "commander-clashes"
    Friend Const Tools As String = "commander-tools"
    Friend Const ArchivePack As String = "commander-archive-pack"
    ' FILEDO-0726: the windows of M6 Part 2.
    Friend Const RenameMany As String = "commander-multi-rename"
    Friend Const CompareFolders As String = "commander-compare-folders"
    Friend Const Duplicates As String = "commander-duplicates"
    ' FILEDO-1324: the window "Statistics and logs".
    Friend Const Statistics As String = "commander-statistics"
    ' Small windows without a page of their own: each opens a topic of another page.
    Friend Const UndoList As String = "commander-undo-list"
    Friend Const QueuePick As String = "commander-queue-pick"
    Friend Const CloseQuestion As String = "commander-close-question"
    Friend Const Bars As String = "commander-bars"
    Friend Const Tree As String = "commander-tree"
    Friend Const FolderHistory As String = "commander-folder-history"
    ' FILEDO-0614: the pages and inherit surfaces of M3 (bars, user commands, chains, helpers and my programs).
    Friend Const ButtonEditor As String = "commander-button-editor"
    Friend Const ChainEditor As String = "commander-chain-editor"
    Friend Const UserCommandEditor As String = "commander-user-command-editor"
    Friend Const CommandPreview As String = "commander-command-preview"
    Friend Const TcBarPreview As String = "commander-tc-bar-preview"
    Friend Const ProgramSaysNo As String = "commander-program-says-no"
    ' FILEDO-0792: External control window inherits the Drives and network page's topic.
    Friend Const ExternalControl As String = "commander-external-control"

    ' FILEDO-0458: the M5 dialogs open a topic of the overview.
    Friend Const SignInDialog As String = "commander-sign-in"
    Friend Const DeviceDialog As String = "commander-device"
    Friend Const PublishDialog As String = "commander-publish"
    Friend Const PasswordDialog As String = "commander-password"
    Friend Const UnpackDialog As String = "commander-unpack"
    Friend Const FolderPinDialog As String = "commander-folder-pin"

    Friend ReadOnly Pages As HelpPageDef() = {
        Page(Main, "cmdr", {
            Part("cmdr", "panels"),
            Topic("cmdr", "bars"),
            Topic("cmdr", "history", "Alt+Down"),
            Part("cmdr", "new-folder", "F7", "new-folder-action"),
            Part("cmdr", "delete", "F8", "delete-action"),
            Part("cmdr", "command-list", "Ctrl+Shift+P", "command-list-action"),
            Topic("cmdr", "thumbnails", "Ctrl+Shift+F1"),
            Topic("cmdr", "archives"),
            Topic("cmdr", "containers"),
            Topic("cmdr", "virtual-disks"),
            Topic("cmdr", "network"),
            Topic("cmdr", "phone"),
            Topic("cmdr", "devices"),
            Topic("cmdr", "device-window"),
            Topic("cmdr", "publish"),
            Topic("cmdr", "columns", "Shift+F1"),
            Topic("cmdr", "addons"),
            Part("cmdr", "help", "F1")},
            {Link(CopyMove, "cmove"), Link(Attributes, "cattr"), Link(Dates, "cdate"), Link(CommandLine, "cline"),
             Link(Viewer, "cview"), Link(QuickView, "cquick"), Link(Search, "csearch"), Link(JobsStrip, "cjobs"), Link(Tools, "ctools"),
             Link(RenameMany, "cmren"), Link(CompareFolders, "ccomp"), Link(Duplicates, "cdups"), Link(Statistics, "cstat")}),
        PageOf(Statistics, "cstat", 3, {
            Part("cstat", "collect"),
            Part("cstat", "view"),
            Part("cstat", "trim"),
            Part("cstat", "reset"),
            Part("cstat", "save"),
            Topic("cstat", "log"),
            Topic("cstat", "log-mode"),
            Topic("cstat", "log-files"),
            Topic("cstat", "log-delete"),
            Topic("cstat", "log-auto"),
            Topic("cstat", "files"),
            HelpButton()},
            {Link(Main, "cmdr"), Link(SettingsId("history-undo"), "cset_history_undo")}),
        Page(Viewer, "cview", {
            Topic("cview", "text", "F3"), Topic("cview", "encoding"), Topic("cview", "wrap"),
            Topic("cview", "hex"), Topic("cview", "find", "Ctrl+F"), HelpButton()},
            {Link(QuickView, "cquick"), Link(SettingsId("viewer"), "cset_viewer"), Link(Main, "cmdr")}),
        Page(QuickView, "cquick", {
            Topic("cquick", "open", "Ctrl+Q"), Topic("cquick", "window", "Ctrl+Shift+Q"),
            Topic("cquick", "content"), Topic("cquick", "fallback"), HelpButton()},
            {Link(Viewer, "cview"), Link(SettingsId("viewer"), "cset_viewer"), Link(Main, "cmdr")}),
        Page(Search, "csearch", {
            Topic("csearch", "criteria", "Alt+F7"), Topic("csearch", "text"), Topic("csearch", "results"),
            Topic("csearch", "stop"), Topic("csearch", "feed"), Topic("csearch", "column"), HelpButton()},
            {Link(SettingsId("search"), "cset_search"), Link(Main, "cmdr")}),
        Page(CopyMove, "cmove", {
            Part("cmove", "destination"),
            Part("cmove", "start"),
            Part("cmove", "copy-way"),
            Part("cmove", "help", "F1")},
            {Link(Main, "cmdr"), Link(Queues, "cqueue"), Link(JobsStrip, "cjobs")}),
        Page(ArchivePack, "capack", {
            Topic("capack", "format", "Alt+F5"),
            Topic("capack", "options"),
            Topic("capack", "password"),
            Topic("capack", "result"),
            HelpButton()},
            {Link(Main, "cmdr"), Link(JobsStrip, "cjobs")}),
        Page(Attributes, "cattr", {
            Part("cattr", "flags"),
            Part("cattr", "recurse"),
            Part("cattr", "help", "F1")},
            {Link(Main, "cmdr")}),
        Page(Dates, "cdate", {
            Part("cdate", "date"),
            Part("cdate", "stamps"),
            Part("cdate", "help", "F1")},
            {Link(Main, "cmdr")}),
        Page(CommandLine, "cline", {
            Part("cline", "line", "Enter"),
            Part("cline", "history"),
            Part("cline", "help", "F1")},
            {Link(Main, "cmdr")}),
        Page(JobsStrip, "cjobs", {
            Part("cjobs", "line", "", "jobs-line"),
            Topic("cjobs", "menu", "Shift+F10"),
            Topic("cjobs", "focus", "Ctrl+J"),
            Topic("cjobs", "stop", "Delete"),
            Topic("cjobs", "undo-run", "Ctrl+Z"),
            Topic("cjobs", "outlive"),
            Topic("cjobs", "update"),
            Topic("cjobs", "admin"),
            UnpinnedHelp()},
            {Link(Queues, "cqueue"), Link(JobDetails, "cdet"), Link(Clashes, "cclash"), Link(Main, "cmdr")}),
        Page(JobDetails, "cdet", {
            Part("cdet", "rows", "", "job-rows"),
            Part("cdet", "stop", "", "job-stop"),
            Topic("cdet", "again"),
            HelpButton()},
            {Link(JobsStrip, "cjobs"), Link(Clashes, "cclash"), Link(Main, "cmdr")}),
        Page(Queues, "cqueue", {
            Topic("cqueue", "place", "F2"),
            Part("cqueue", "lines", "", "queue-lines"),
            Part("cqueue", "named", "", "queue-named"),
            Part("cqueue", "hold", "", "queue-hold"),
            Topic("cqueue", "queue-pick", "F2"),
            HelpButton()},
            {Link(JobsStrip, "cjobs"), Link(CopyMove, "cmove"), Link(SettingsId("jobs-queues"), "cset_jobs_queues"), Link(Main, "cmdr")}),
        Page(Clashes, "cclash", {
            Topic("cclash", "when"),
            Part("cclash", "all", "", "clash-all"),
            Part("cclash", "each", "", "clash-each"),
            Part("cclash", "run", "", "clash-run"),
            HelpButton()},
            {Link(JobsStrip, "cjobs"), Link(SettingsId("jobs-queues"), "cset_jobs_queues"), Link(Main, "cmdr")}),
        Page(Tools, "ctools", {
            Topic("ctools", "selection"),
            Topic("ctools", "sizes", "Shift+Alt+Enter"),
            Topic("ctools", "checksums"),
            Topic("ctools", "duplicates"),
            Topic("ctools", "backup"),
            Topic("ctools", "offload", "Shift+Alt+F6"),
            Topic("ctools", "secure"),
            Topic("ctools", "wipe"),
            Topic("ctools", "drive"),
            Topic("ctools", "vdisks"),
            UnpinnedHelp()},
            {Link(Duplicates, "cdups"), Link(CompareFolders, "ccomp"), Link(JobsStrip, "cjobs"), Link(Main, "cmdr")}),
        PageOf(RenameMany, "cmren", 3, {
            Part("cmren", "preset", "", "mren-preset"),
            Part("cmren", "name-mask", "", "mren-name-mask"),
            Part("cmren", "find", "", "mren-find"),
            Part("cmren", "case", "", "mren-case"),
            Part("cmren", "counter", "", "mren-counter"),
            Part("cmren", "cyrflip", "", "mren-cyrflip"),
            Part("cmren", "preview", "", "mren-preview"),
            Part("cmren", "start", "", "mren-start"),
            Topic("cmren", "undo", "Ctrl+Z"),
            Topic("cmren", "column"),
            HelpButton()},
            {Link(SettingsId("rename-presets"), "cset_rename_presets"), Link(JobsStrip, "cjobs"), Link(Main, "cmdr")}),
        PageOf(CompareFolders, "ccomp", 3, {
            PartById("ccomp", "quick", "SyncQuick"),
            PartById("ccomp", "recurse", "SyncRecurse"),
            PartById("ccomp", "compare", "SyncCompare"),
            PartById("ccomp", "show", "SyncFilterAll"),
            PartById("ccomp", "direction", "SyncDirection"),
            PartById("ccomp", "run", "SyncRun"),
            Topic("ccomp", "undo", "Ctrl+Z"),
            HelpButton()},
            {Link(SettingsId("compare-sync"), "cset_compare_sync"), Link(JobsStrip, "cjobs"), Link(Main, "cmdr")}),
        PageOf(Duplicates, "cdups", 3, {
            PartById("cdups", "places", "DupPlaces"),
            PartById("cdups", "scan", "DupScan"),
            PartById("cdups", "by-date", "DupKeepNewest"),
            PartById("cdups", "by-folder", "DupKeepFolderBox"),
            PartById("cdups", "groups", "DupGroups"),
            PartById("cdups", "apply", "DupApply"),
            Topic("cdups", "undo", "Ctrl+Z"),
            HelpButton()},
            {Link(Tools, "ctools"), Link(JobsStrip, "cjobs"), Link(Main, "cmdr")}),
        Page(ButtonEditor, "cbtn", {
            Part("cbtn", "caption"),
            Part("cbtn", "key"),
            Part("cbtn", "target"),
            Part("cbtn", "parameters"),
            Part("cbtn", "run-mode"),
            Part("cbtn", "admin"),
            Part("cbtn", "clicks"),
            HelpButton()},
            {Link(SettingsId("bars"), "cset_bars"), Link(ChainEditor, "cchain"),
             Link(SettingsId("user-commands"), "cset_user_commands"), Link(Main, "cmdr")}),
        Page(ChainEditor, "cchain", {
            Part("cchain", "name"),
            Part("cchain", "steps"),
            Part("cchain", "bar"),
            Part("cchain", "key"),
            Topic("cchain", "run"),
            HelpButton()},
            {Link(ButtonEditor, "cbtn"), Link(SettingsId("bars"), "cset_bars"), Link(JobsStrip, "cjobs"), Link(Main, "cmdr")}),
        SettingsPage("general", "theme"),
        SettingsPageOf("colours", New List(Of HelpElementDef) From {
            SettingsLead("colours", "scheme-mode"),
            SettingsRow("colours", "classic-dialogs"),
            SettingsRow("colours", "export-scheme"),
            SettingsRow("colours", "import-scheme"),
            SettingsRow("colours", "read-far-file"),
            Topic("cset_colours", "contrast")}, "general"),
        SettingsPageOf("file-colours", New List(Of HelpElementDef) From {
            SettingsLead("file-colours", "colours-age"),
            PartById("cset_file_colours", "rules-list", "colour-rules"),
            Topic("cset_file_colours", "conditions"),
            Topic("cset_file_colours", "rule-colours")}, "general"),
        SettingsPage("font-list", "panel-font-size"),
        SettingsPageOf("columns", New List(Of HelpElementDef) From {
            SettingsRow("columns", "colview-folder-sizes"),
            SettingsRow("columns", "columns-reset-all"),
            PartById("cset_columns", "list", "column-views"),
            Topic("cset_columns", "edit"),
            Topic("cset_columns", "keys", "Shift+F1")}, "general"),
        SettingsPageOf("layout", New List(Of HelpElementDef) From {
            SettingsRow("layout", "readouts-place"),
            PartById("cset_layout", "readouts", "readout-time"),
            SettingsLead("layout", "panels")}, "general"),
        SettingsPage("folders-tabs", "new-tab-place"),
        SettingsPage("hotlist", "hotlist-list"),
        SettingsPage("selection-mouse", "right-button"),
        SettingsPage("quick-search", "quick-search"),
        SettingsPageOf("drives-network", New List(Of HelpElementDef) From {
            New HelpElementDef("watch-folders", "help_cset_drives_network_name", "help_cset_drives_network_one", "help_cset_drives_network_full", "", "", "", "setting:watch-folders", ""),
            Topic("cset_drives_network", "external-control"),
            Topic("cset_drives_network", "places"),
            Topic("cset_drives_network", "account"),
            Topic("cset_drives_network", "publishing")}, "general"),
        SettingsPage("keys", "key-map"),
        SettingsPageOf("bars", New List(Of HelpElementDef) From {
            SettingsRow("bars", "center-bar"),
            SettingsRow("bars", "bar-icons"),
            SettingsRow("bars", "bars-list"),
            Topic("cset_bars", "bars-tc-read"),
            Topic("cset_bars", "bars-tc-preview")}, "general"),
        SettingsPageOf("user-commands", New List(Of HelpElementDef) From {
            SettingsRow("user-commands", "ucmd-tc-read"),
            SettingsRow("user-commands", "ucmd-tc-preview"),
            Topic("cset_user_commands", "ucmd-list"),
            Topic("cset_user_commands", "ucmd-editor"),
            Topic("cset_user_commands", "command-preview")}, "general"),
        SettingsPage("copy-move-delete", "copy-way", "enter-does"),
        SettingsRows("jobs-queues", "disk-lines", "progress-window", "clash-way", "clash-rule", "queue-rule", "queue-hold", "queue-add"),
        SettingsRows("history-undo", "history-lines", "undo-all"),
        SettingsRows("when-closes", "on-close", "logon-jobs", "end-notice", "end-sound"),
        SettingsPage("questions", "ask-delete-for-good"),
        SettingsPageOf("my-programs", New List(Of HelpElementDef) From {
            New HelpElementDef("programs-again", "help_cset_my_programs_name", "help_cset_my_programs_one", "help_cset_my_programs_full", "", "", "", "setting:programs-again", ""),
            SettingsRow("my-programs", "program-show"),
            SettingsRow("my-programs", "twin-picture-sheet"),
            SettingsRow("my-programs", "twin-picture-compare"),
            Topic("cset_my_programs", "program-says-no"),
            Topic("cset_my_programs", "declared-actions")}, "general"),
        SettingsPageOf("add-ons", New List(Of HelpElementDef) From {
            SettingsRow("add-ons", "addons-owner-policy"),
            SettingsRow("add-ons", "addons-install"),
            PartById("cset_add_ons", "list", "addons-list"),
            Topic("cset_add_ons", "use"),
            Topic("cset_add_ons", "store")}, "general"),
        SettingsPage("open-with", "open-media"),
        SettingsRows("archives", "archive-enter", "archive-temp-delete", "archive-pack-format", "archive-unpack-folder",
                     "archive-background", "archive-kinds-7zip", "archive-kinds-fms"),
        SettingsRows("thumbnails", "thumb-size", "thumb-captions", "thumb-cache-limit", "thumb-cache-folder", "thumb-empty-cache", "thumb-auto-switch"),
        SettingsRows("viewer", "viewer-wrap", "viewer-width", "viewer-encoding", "viewer-hex-width", "viewer-case", "viewer-whole-word", "viewer-quickview-mode"),
        SettingsRows("search", "search-saved-list", "search-clear-saved", "search-everything", "search-encodings", "search-feed-mode"),
        SettingsPageOf("sort-to", New List(Of HelpElementDef) From {
            SettingsRow("sort-to", "sortto-dest-1"),
            SettingsRow("sort-to", "sortto-next"),
            Topic("cset_sort_to", "sort-keys", "Ctrl+Shift+D")}, "general"),
        SettingsRows("rename-presets", "rename-preset-music", "rename-cyrflip", "rename-cyrflip-status"),
        SettingsRows("compare-sync", "sync-mode", "sync-recurse", "sync-recycle-bin"),
        SettingsRows("helper-programs", "helper-compare", "helper-everything", "helper-console", "helper-powershell"),
        SettingsPage("startup-windows", "windows"),
        SettingsPage("settings-file", "settings-folder"),
        SettingsPageOf("total-commander", New List(Of HelpElementDef) From {
            SettingsLead("total-commander", "tc-preview"),
            SettingsRow("total-commander", "tc-open-in-tc"),
            SettingsRow("total-commander", "tc-bars-preview"),
            SettingsRow("total-commander", "tc-bars-take"),
            SettingsRow("total-commander", "tc-bars-undo"),
            Topic("cset_total_commander", "repeat-read"),
            Topic("cset_total_commander", "columns-kinds")}, "general"),
        SettingsPage("about", "about-version"),
        New HelpPageDef(FirstStart, "cfirst", FirstStart, "help_cfirst_title", "help_cfirst_for",
                        {"help_cfirst_step1", "help_cfirst_step2"}, "",
                        {Part("cfirst", "language"), Part("cfirst", "look"), Part("cfirst", "keys"),
                         Part("cfirst", "take"), Part("cfirst", "place"), Part("cfirst", "corners"), HelpButton()},
                        {Link(SettingsId("general"), "cset_general"), Link(SettingsId("total-commander"), "cset_total_commander"),
                         Link(SettingsId("settings-file"), "cset_settings_file")}, FirstStart)
    }

    Friend Function SettingsId(pageId As String) As String
        Return Settings & "-" & pageId
    End Function

    ' A page of one setting, plus further rows of the page named after it (their own keys carry the row's id).
    Private Function SettingsPage(pageId As String, anchor As String, ParamArray more As String()) As HelpPageDef
        Dim elements As New List(Of HelpElementDef) From {SettingsLead(pageId, anchor)}
        elements.AddRange(more.Select(Function(row) SettingsRow(pageId, row)))
        Return SettingsPageOf(pageId, elements, "general")
    End Function

    ' The page's first setting; its keys carry the page name only.
    Private Function SettingsLead(pageId As String, anchor As String) As HelpElementDef
        Dim stem = SettingsStem(pageId)
        Return New HelpElementDef(anchor, stem & "_name", stem & "_one", stem & "_full", "", "", "", "setting:" & anchor, "")
    End Function

    ' A page that explains every row of its Settings page.
    Private Function SettingsRows(pageId As String, ParamArray rows As String()) As HelpPageDef
        Return SettingsPageOf(pageId, rows.Select(Function(row) SettingsRow(pageId, row)).ToList(), "general")
    End Function

    Private Function SettingsStem(pageId As String) As String
        Return "help_cset_" & pageId.Replace("-"c, "_"c)
    End Function

    Private Function SettingsRow(pageId As String, anchor As String) As HelpElementDef
        Dim stem = SettingsStem(pageId) & "_" & anchor.Replace("-"c, "_"c)
        Return New HelpElementDef(anchor, stem & "_name", stem & "_one", stem & "_full", "", "", "", "setting:" & anchor, "")
    End Function

    Private Function SettingsPageOf(pageId As String, elements As List(Of HelpElementDef), general As String) As HelpPageDef
        Dim id = SettingsId(pageId)
        Dim prefix = "cset_" & pageId.Replace("-"c, "_"c)
        Dim stem = "help_" & prefix
        Dim related = If(pageId = general, Link(FirstStart, "cfirst"), Link(SettingsId(general), "cset_general"))
        elements.Add(HelpButton())
        Return New HelpPageDef(id, prefix, id, stem & "_title", stem & "_for",
                               Array.Empty(Of String)(), "help_cset_noorder", elements.ToArray(),
                               {related, Link(Main, "cmdr")}, id)
    End Function

    Private Function HelpButton() As HelpElementDef
        Return Part("cmove", "help", "F1")
    End Function

    ' The help of a surface that draws no help button: explained, never pinned on the picture.
    Private Function UnpinnedHelp() As HelpElementDef
        Return Topic("cmove", "help", "F1")
    End Function

    Friend Function InheritedElement(surface As String) As String
        Select Case surface
            Case NewFolder : Return "new-folder"
            Case Delete : Return "delete"
            Case CommandList : Return "command-list"
            Case UndoList : Return "undo-run"
            Case JobProgress : Return "rows"
            Case QueuePick : Return "queue-pick"
            Case CloseQuestion : Return "on-close"
            Case Bars : Return "bars"
            Case FolderHistory : Return "history"
            Case UserCommandEditor : Return "ucmd-editor"
            Case CommandPreview : Return "command-preview"
            Case TcBarPreview : Return "bars-tc-preview"
            Case ProgramSaysNo : Return "program-says-no"
            Case ExternalControl : Return "external-control"
            Case SignInDialog : Return "devices"
            Case FolderPinDialog : Return "devices"
            Case DeviceDialog : Return "device-window"
            Case PublishDialog : Return "publish"
            Case PasswordDialog : Return "containers"
            Case UnpackDialog : Return "archives"
            Case Viewer : Return "text"
            Case QuickView : Return "content"
            Case Search : Return "criteria"
            Case Else : Return ""
        End Select
    End Function

    Private Function Page(id As String, prefix As String, elements As HelpElementDef(), related As HelpLinkDef()) As HelpPageDef
        Return PageOf(id, prefix, 1, elements, related)
    End Function

    Private Function PageOf(id As String, prefix As String, steps As Integer, elements As HelpElementDef(),
                            related As HelpLinkDef()) As HelpPageDef
        Dim stem = "help_" & prefix
        Return New HelpPageDef(id, prefix, id, stem & "_title", stem & "_for",
                               Enumerable.Range(1, steps).Select(Function(n) stem & "_step" & n.ToString()).ToArray(), "",
                               elements, related, id)
    End Function

    Private Function Part(prefix As String, id As String, Optional chord As String = "", Optional locator As String = Nothing) As HelpElementDef
        Dim stem = "help_" & prefix & "_" & id.Replace("-"c, "_"c)
        Return New HelpElementDef(id, stem & "_name", stem & "_one", stem & "_full",
                                  "", "", chord, "help:" & If(locator, id), "")
    End Function

    ' A part whose control has an automation id of its own, without the "help:" prefix.
    Private Function PartById(prefix As String, id As String, automationId As String) As HelpElementDef
        Dim stem = "help_" & prefix & "_" & id.Replace("-"c, "_"c)
        Return New HelpElementDef(id, stem & "_name", stem & "_one", stem & "_full", "", "", "", automationId, "")
    End Function

    ' A subject of the surface that is no single element of its picture.
    Private Function Topic(prefix As String, id As String, Optional chord As String = "") As HelpElementDef
        Dim stem = "help_" & prefix & "_" & id.Replace("-"c, "_"c)
        Return New HelpElementDef(id, stem & "_name", stem & "_one", stem & "_full", "", "", chord, "", "")
    End Function

    Private Function Link(id As String, prefix As String) As HelpLinkDef
        Return New HelpLinkDef("window", id, "help_" & prefix & "_title", "help_" & prefix & "_for")
    End Function
End Module
