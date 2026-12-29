Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Text.Json.Nodes

' Selective category toggles for Total Commander import (FILEDO-1623).
Public NotInheritable Class TcImportSelection
    Public Property BarsAndPrograms As Boolean = True
    Public Property TabsAndWorkspaces As Boolean = True
    Public Property Hotlist As Boolean = True
    Public Property Keys As Boolean = True
    Public Property ColoursAndLayout As Boolean = True

    Public Shared Function All() As TcImportSelection
        Return New TcImportSelection()
    End Function

    Public Shared Function None() As TcImportSelection
        Return New TcImportSelection() With {
            .BarsAndPrograms = False,
            .TabsAndWorkspaces = False,
            .Hotlist = False,
            .Keys = False,
            .ColoursAndLayout = False}
    End Function

    Public ReadOnly Property AnySelected As Boolean
        Get
            Return BarsAndPrograms OrElse TabsAndWorkspaces OrElse Hotlist OrElse Keys OrElse ColoursAndLayout
        End Get
    End Property

    Public ReadOnly Property AnyCoreSelected As Boolean
        Get
            Return TabsAndWorkspaces OrElse Hotlist OrElse Keys OrElse ColoursAndLayout
        End Get
    End Property

    Public ReadOnly Property AllCoreSelected As Boolean
        Get
            Return TabsAndWorkspaces AndAlso Hotlist AndAlso Keys AndAlso ColoursAndLayout
        End Get
    End Property

    Public Function Clone() As TcImportSelection
        Return New TcImportSelection() With {
            .BarsAndPrograms = BarsAndPrograms,
            .TabsAndWorkspaces = TabsAndWorkspaces,
            .Hotlist = Hotlist,
            .Keys = Keys,
            .ColoursAndLayout = ColoursAndLayout}
    End Function
End Class

' Taking over from Total Commander (FILEDO-0406), the writing half: builds the "My Total Commander"
' colour scheme from what was read, sums up a preview (counts and what is not taken, with the reason),
' puts everything in place on "Take over", and undoes the last take-over. Only Commander's own settings
' folder is written; every value a take-over replaces is kept first, so Undo puts back exactly what was there.
Public NotInheritable Class TcTakeover

    Public Const SchemeId As String = "my-total-commander"
    Public Const SchemeName As String = "My Total Commander"
    Public Const MineOfferedSetting As String = KeyMap.OfferedSetting
    Public Const RulesSetting As String = "colours.tcRules"
    ' One switch: the colour rules read from Total Commander apply in every scheme, not only in "My Total Commander".
    Public Const RulesEverywhereSetting As String = "colours.tcRulesEverywhere"
    Public Const MasksSetting As String = "tc.selectionMasks"
    Public Const NewFolderSetting As String = "tc.newFolderNames"
    Public Const ReadSetting As String = "tc.read"
    Public Const UndoSetting As String = "tc.undo"
    Public Const SnapshotSetting As String = "tc.snapshot"

    ' The settings a take-over writes, grouped per category. Undo restores each captured key.
    Private Shared ReadOnly KeysSharedNames As String() = {KeyMap.MineSetting, MineOfferedSetting}
    Private Shared ReadOnly HotlistSharedNames As String() = {Hotlist.SettingName}
    Private Shared ReadOnly TabsSharedNames As String() = {WorkspaceList.Setting, CommandHistory.Setting}
    Private Shared ReadOnly ColoursSharedNames As String() = {
        SchemeLibrary.SchemeSetting, SchemeLibrary.PanelFontSetting, LookOptions.SchemeModeSetting,
        RulesSetting, RulesEverywhereSetting, MasksSetting, NewFolderSetting,
        PanelOptions.OpenClicksSetting, PanelOptions.SpaceMovesSetting,
        LookOptions.YearSetting, CommanderWindow.RightButtonSetting,
        LookOptions.CommandLineSetting, LookOptions.StatusSetting, LookOptions.FKeysSetting,
        LookOptions.TabsSetting, LookOptions.HeaderSetting, LookOptions.PathLineSetting,
        ColumnViewStore.SettingKey}
    Private Shared ReadOnly MetaSharedNames As String() = {ReadSetting, SnapshotSetting}

    Private Shared ReadOnly SharedNames As String() = KeysSharedNames.Concat(HotlistSharedNames).
        Concat(TabsSharedNames).Concat(ColoursSharedNames).Concat(MetaSharedNames).ToArray()

    ' ---- the colour scheme ------------------------------------------------------------------------

    ' The scheme's JSON: the dark or light Total Commander scheme as the base, with the colours and font
    ' read on top. Nothing, with the reason, when the result does not parse.
    Public Shared Function BuildSchemeJson(s As TcSettings, ByRef problem As String) As String
        problem = Nothing
        Dim surface As System.Windows.Media.Color
        Dim dark = Not s.Colors.TryGetValue("surface", surface) OrElse Luminance(surface) < 0.4
        Dim basePath = Path.Combine(SchemeLibrary.BuiltinFolder, If(dark, "total-commander-dark.json", "total-commander-light.json"))
        Dim root As JsonObject
        Try
            root = CType(JsonNode.Parse(File.ReadAllText(basePath)), JsonObject)
        Catch ex As Exception
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.baseUnreadable"), ex.GetType().Name)
            Return Nothing
        End Try
        root("name") = SchemeName
        root("dark") = dark
        Dim colors = CType(root("colors"), JsonObject)
        ' FILEDO-0923: under a frame cursor the row is not filled, so cursor.bar and cursor.text paint only
        ' the chrome (tabs, drive buttons, bar categories, menu highlight). Total Commander's cursor colour
        ' goes to the frame there; the fill and its ink stay the base scheme's.
        Dim frameCursor = root("cursor")?.ToString() = "frame"
        For Each pair In s.Colors
            If frameCursor AndAlso pair.Key = "cursor.text" Then Continue For
            colors(If(frameCursor AndAlso pair.Key = "cursor.bar", "cursor.frame", pair.Key)) = Hex(pair.Value)
        Next
        If s.Colors.ContainsKey("mark.text") Then colors("mark.cursor") = Hex(s.Colors("mark.text"))
        If s.Colors.ContainsKey("text") Then
            colors("cmdline.text") = Hex(s.Colors("text"))
            colors("jobs.text") = Hex(s.Colors("text"))
        End If
        If s.Colors.ContainsKey("surface") Then
            colors("cmdline.surface") = Hex(s.Colors("surface"))
            colors("jobs.surface") = Hex(s.Colors("surface"))
        End If
        ' FILEDO-1526: seed independent tab/title text roles when TC specifies only their background,
        ' so Lifted() adjusts only that tab/title's ink without changing cursor.text or header.text.
        If s.Colors.ContainsKey("tab.active.surface") AndAlso Not s.Colors.ContainsKey("tab.active.text") Then
            colors("tab.active.text") = colors("cursor.text")?.ToString()
        End If
        If s.Colors.ContainsKey("tab.inactive.surface") AndAlso Not s.Colors.ContainsKey("tab.inactive.text") Then
            colors("tab.inactive.text") = colors("keybar.text")?.ToString()
        End If
        If s.Colors.ContainsKey("title.active.surface") AndAlso Not s.Colors.ContainsKey("title.active.text") Then
            colors("title.active.text") = colors("header.text")?.ToString()
        End If
        If s.Colors.ContainsKey("title.inactive.surface") AndAlso Not s.Colors.ContainsKey("title.inactive.text") Then
            colors("title.inactive.text") = colors("header.text")?.ToString()
        End If
        If Not String.IsNullOrWhiteSpace(s.FontName) Then
            Dim font = TryCast(root("font"), JsonObject)
            If font Is Nothing Then
                font = New JsonObject()
                root("font") = font
            End If
            font("panel") = s.FontName
        End If
        Dim json = root.ToJsonString(New JsonSerializerOptions With {.WriteIndented = True})
        If PanelScheme.Parse(json, SchemeId, "user", problem) Is Nothing Then Return Nothing
        Return json
    End Function

    Private Shared Function Hex(c As System.Windows.Media.Color) As String
        Return "#" & c.R.ToString("X2") & c.G.ToString("X2") & c.B.ToString("X2")
    End Function

    Private Shared Function Luminance(c As System.Windows.Media.Color) As Double
        Return (0.2126 * c.R + 0.7152 * c.G + 0.0722 * c.B) / 255.0
    End Function

    ' ---- preview ----------------------------------------------------------------------------------

    ' Counts only (no names, no paths): safe for logs and evidence.
    Public Shared Function Counts(s As TcSettings) As JsonObject
        Dim panelViews = If(s.LeftPanel.HasAny, 1, 0) + If(s.RightPanel.HasAny, 1, 0)
        Return New JsonObject From {
            {"hotlistEntries", s.HotlistEntries}, {"hotlistLines", s.Hotlist.Lines.Count},
            {"leftTabs", s.LeftTabs.Count}, {"rightTabs", s.RightTabs.Count},
            {"lockedTabs", s.LockedTabsCount}, {"captionedTabs", s.CaptionedTabsCount},
            {"workspaces", s.Workspaces.Count}, {"leftHistory", s.LeftHistory.Count},
            {"rightHistory", s.RightHistory.Count}, {"commandHistory", s.CommandHistory.Count},
            {"savedSearches", s.SavedSearches.Count}, {"panelViews", panelViews},
            {"keyLines", s.Keys.Count}, {"keysTaken", s.Count(TcKeyVerdict.Taken)}, {"keysHeld", s.Count(TcKeyVerdict.Held)},
            {"keysOfferedOff", s.Count(TcKeyVerdict.OfferedOff)}, {"keysDropped", s.Count(TcKeyVerdict.Dropped)},
            {"colours", s.Colors.Count}, {"colourRules", s.ColorRules.Count}, {"font", Not String.IsNullOrEmpty(s.FontName)},
            {"selectionMasks", s.SelectionMasks.Count}, {"newFolderNames", s.NewFolderNames.Count},
            {"settingsProposed", s.ProposedSettingsCount}, {"settingsSkipped", s.SkippedConfigItems.Count}, {"notRead", s.NotRead.Count},
            {"columnViews", s.ColumnViewsTaken}, {"columnViewsNotTaken", s.ColumnViews.Count - s.ColumnViewsTaken},
            {"columns", s.ColumnsMapped}, {"columnsNotTaken", s.ColumnsSkipped},
            {"associations", s.Associations.Count}, {"associationsMapped", s.AssociationCount(TcAssociationVerdict.Mapped)},
            {"associationsOwn", s.AssociationCount(TcAssociationVerdict.OwnHandling)}, {"associationsNotTaken", s.AssociationCount(TcAssociationVerdict.Skipped)},
            {"tabTitleColours", s.TabTitleColourCount}}
    End Function

    ' The preview the window shows: everything read, proposed settings, then what is not taken and why.
    ' Names appear here only, on screen.
    Public Shared Function PreviewLines(s As TcSettings, Optional language As String = Nothing) As List(Of String)
        Return PreviewLines(s, TcImportSelection.All(), language, Nothing)
    End Function

    ' Filtered preview matching the selected import categories (FILEDO-1623).
    Public Shared Function PreviewLines(s As TcSettings, selection As TcImportSelection,
                                        Optional language As String = Nothing,
                                        Optional barSet As TcBarSet = Nothing) As List(Of String)
        Dim sel = If(selection, TcImportSelection.All())
        Dim t = Function(key As String) CommanderText.T(key, language)
        Dim culture = Globalization.CultureInfo.CurrentCulture
        If Not sel.AnySelected Then Return New List(Of String) From {t("tc.takeover.nothingSelected")}
        Dim lines As New List(Of String)()
        If sel.BarsAndPrograms AndAlso barSet IsNot Nothing Then
            lines.Add(String.Format(culture, t("tc.takeover.barsSummary"), barSet.Bars.Count, barSet.Buttons, barSet.UserCommands.Count))
        End If
        If sel.Hotlist Then
            lines.Add(String.Format(culture, t("tc.takeover.hotlist"), s.HotlistEntries))
        End If
        If sel.TabsAndWorkspaces Then
            If s.LockedTabsCount > 0 OrElse s.CaptionedTabsCount > 0 Then
                lines.Add(String.Format(culture, t("tc.takeover.tabsDetail"), s.LeftTabs.Count, s.RightTabs.Count, s.LockedTabsCount, s.CaptionedTabsCount))
            Else
                lines.Add(String.Format(culture, t("tc.takeover.tabs"), s.LeftTabs.Count, s.RightTabs.Count))
            End If
            Dim panelViews = If(s.LeftPanel.HasAny, 1, 0) + If(s.RightPanel.HasAny, 1, 0)
            If panelViews > 0 Then lines.Add(String.Format(culture, t("tc.takeover.panelViews"), panelViews))
            If s.Workspaces.Count > 0 Then lines.Add(String.Format(culture, t("tc.takeover.workspaces"), s.Workspaces.Count))
            If s.LeftHistory.Count > 0 OrElse s.RightHistory.Count > 0 OrElse s.CommandHistory.Count > 0 Then
                lines.Add(String.Format(culture, t("tc.takeover.history"), s.LeftHistory.Count, s.RightHistory.Count, s.CommandHistory.Count))
            End If
            If s.SavedSearches.Count > 0 Then lines.Add(String.Format(culture, t("tc.takeover.savedSearches"), s.SavedSearches.Count))
        End If
        If sel.Keys Then
            lines.Add(String.Format(culture, t("tc.takeover.keys"),
                                    s.Count(TcKeyVerdict.Taken), s.Count(TcKeyVerdict.Held),
                                    s.Count(TcKeyVerdict.OfferedOff), s.Count(TcKeyVerdict.Dropped)))
        End If
        If sel.ColoursAndLayout Then
            lines.Add(String.Format(culture, t("tc.takeover.colours"), s.Colors.Count, s.ColorRules.Count) &
                      If(String.IsNullOrEmpty(s.FontName), "", String.Format(culture, t("tc.takeover.font"), s.FontName)))
            lines.Add(String.Format(culture, t("tc.takeover.masks"), s.SelectionMasks.Count, s.NewFolderNames.Count))
            If s.OpenClicks IsNot Nothing Then
                lines.Add(String.Format(culture, t("tc.takeover.setting"), t("row.mouse.clicks"), t("mouse.clicks." & s.OpenClicks)))
            End If
            If s.SpaceMovesDown.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.setting"), t("row.space.moves"), t(If(s.SpaceMovesDown.Value, "tc.takeover.on", "tc.takeover.off"))))
            End If
            If s.YearDigits IsNot Nothing Then
                lines.Add(String.Format(culture, t("tc.takeover.setting"), t("row.list.year"), t("list.year." & s.YearDigits)))
            End If
            If s.RightButtonSelects.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.setting"), t("row.mouse.right"), t(If(s.RightButtonSelects.Value, "mouse.right.select", "mouse.right.menu"))))
            End If
            If s.ShowCommandLine.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.layout"), t("row.layout.commandLine"), t(If(s.ShowCommandLine.Value, "tc.takeover.show", "tc.takeover.hide"))))
            End If
            If s.ShowStatus.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.layout"), t("row.layout.status"), t(If(s.ShowStatus.Value, "tc.takeover.show", "tc.takeover.hide"))))
            End If
            If s.ShowFKeys.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.layout"), t("row.layout.fkeys"), t(If(s.ShowFKeys.Value, "tc.takeover.show", "tc.takeover.hide"))))
            End If
            If s.ShowTabs.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.layout"), t("row.layout.tabs"), t(If(s.ShowTabs.Value, "tc.takeover.show", "tc.takeover.hide"))))
            End If
            If s.ShowHeader.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.layout"), t("row.layout.header"), t(If(s.ShowHeader.Value, "tc.takeover.show", "tc.takeover.hide"))))
            End If
            If s.ShowPath.HasValue Then
                lines.Add(String.Format(culture, t("tc.takeover.layout"), t("row.layout.path"), t(If(s.ShowPath.Value, "tc.takeover.show", "tc.takeover.hide"))))
            End If
            ' FILEDO-1536: column views, file-kind actions, tab and title colours, and the readouts Total Commander lacks.
            If s.ColumnViews.Count > 0 Then
                lines.Add(String.Format(culture, t("tc.takeover.views"), s.ColumnViewsTaken, s.ColumnViews.Count - s.ColumnViewsTaken, s.ColumnsMapped, s.ColumnsSkipped))
                For Each v In s.ColumnViews
                    If Not v.Taken Then lines.Add(String.Format(culture, t("tc.takeover.notTakenView"), v.Title, t("tc.view.noColumns")))
                    For Each c In v.Skipped
                        lines.Add(String.Format(culture, t("tc.takeover.notTakenColumn"), c.Source, v.Title, t(c.ReasonKey)))
                    Next
                    If v.RefusedChord.Length > 0 Then lines.Add(String.Format(culture, t("tc.takeover.notTakenViewKey"), v.RefusedChord, v.Title, t(v.RefusedKey)))
                    If v.SortNotTakenKey.Length > 0 Then lines.Add(String.Format(culture, t("tc.takeover.notTakenViewSort"), v.Title, t(v.SortNotTakenKey)))
                Next
            End If
            If s.Associations.Count > 0 Then
                lines.Add(String.Format(culture, t("tc.takeover.assoc"), s.AssociationCount(TcAssociationVerdict.Mapped),
                                        s.AssociationCount(TcAssociationVerdict.OwnHandling), s.AssociationCount(TcAssociationVerdict.Skipped)))
                For Each a In s.Associations.Where(Function(x) x.Verdict = TcAssociationVerdict.Skipped)
                    lines.Add(String.Format(culture, t("tc.takeover.notTakenAssoc"), a.Filter, t(a.ReasonKey)))
                Next
            End If
            If s.TabTitleColourCount > 0 Then lines.Add(String.Format(culture, t("tc.takeover.tabTitle"), s.TabTitleColourCount))
            lines.Add(t("tc.takeover.readouts"))
        End If
        If sel.Keys Then
            For Each k In s.Keys.Where(Function(r) r.Verdict = TcKeyVerdict.Dropped)
                lines.Add(String.Format(culture, t("tc.takeover.notTakenKey"), If(k.Chord, k.TcKey), k.TcCommand, k.Reason))
            Next
            For Each k In s.Keys.Where(Function(r) r.Verdict = TcKeyVerdict.Held AndAlso (r.Chord Is Nothing OrElse KeyChord.Canonical(r.Chord) Is Nothing))
                lines.Add(String.Format(culture, t("tc.takeover.waitingKey"), If(k.Chord, k.TcKey), k.TcCommand, k.Reason))
            Next
        End If
        If sel.ColoursAndLayout Then
            For Each r In s.ColorRules.Where(Function(x) x.NotTaken IsNot Nothing)
                Dim reason = If(r.NotTakenKey IsNot Nothing, t(r.NotTakenKey), r.NotTaken)
                lines.Add(String.Format(culture, t("tc.takeover.notTakenRule"), r.Search, reason))
            Next
        End If
        For Each n In s.NotRead
            lines.Add(String.Format(culture, t("tc.ucmd.notRead"), n))
        Next
        If sel.ColoursAndLayout Then
            If s.SkippedConfigItems.Count > 0 Then
                For Each item In s.SkippedConfigItems
                    Select Case item.Kind
                        Case TcSkipKind.Malformed01
                            lines.Add(String.Format(culture, t("tc.takeover.skipMalformed"), item.Key, item.RawValue))
                        Case TcSkipKind.HiddenSystem
                            lines.Add(t("tc.takeover.skipHiddenSystem"))
                        Case TcSkipKind.NoLayoutEquivalent
                            lines.Add(String.Format(culture, t("tc.takeover.skipLayout"), item.Key))
                    End Select
                Next
            Else
                For Each sk In s.SkippedConfig
                    lines.Add(String.Format(culture, t("tc.ucmd.notTaken"), sk))
                Next
            End If
        End If
        Return lines
    End Function

    ' ---- take over and undo -----------------------------------------------------------------------

    ' Puts selected categories read from Total Commander in place. The values it replaces are kept for Undo.
    ' Nothing on success, else the reason (nothing is written then).
    Public Shared Function Apply(store As SettingsStore, s As TcSettings,
                                 Optional windowSlot As Integer = 0,
                                 Optional selection As TcImportSelection = Nothing) As String
        Dim sel = If(selection, TcImportSelection.All())
        If Not sel.AnyCoreSelected Then Return Nothing
        Dim problem As String = Nothing
        Dim schemeJson As String = Nothing
        If sel.ColoursAndLayout Then
            schemeJson = BuildSchemeJson(s, problem)
            If schemeJson Is Nothing Then Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.takeover.schemeFail"), problem)
        End If
        Dim sh = store.SharedPart
        Dim pc = store.PcPart
        Dim schemeFile = Path.Combine(SchemeLibrary.UserFolder(store), SchemeId & ".json")
        Dim savedSearchesFile = Path.Combine(store.Folder, SavedSearchStore.FileName)

        Dim touchedShared As New List(Of String)(MetaSharedNames)
        If sel.Keys Then touchedShared.AddRange(KeysSharedNames)
        If sel.Hotlist Then touchedShared.AddRange(HotlistSharedNames)
        If sel.TabsAndWorkspaces Then touchedShared.AddRange(TabsSharedNames)
        If sel.ColoursAndLayout Then touchedShared.AddRange(ColoursSharedNames)

        Dim capturePanels = sel.TabsAndWorkspaces AndAlso
            (s.LeftTabs.Count > 0 OrElse s.RightTabs.Count > 0 OrElse s.LeftPanel.HasAny OrElse s.RightPanel.HasAny OrElse
             s.LeftHistory.Count > 0 OrElse s.RightHistory.Count > 0)
        Dim captureSavedSearches = sel.TabsAndWorkspaces AndAlso s.SavedSearches.Count > 0

        Dim undo = BuildUndoSnapshot(sh, pc, touchedShared, schemeFile, sel.ColoursAndLayout,
                                     savedSearchesFile, captureSavedSearches, WindowPanels.KeyFor(windowSlot), capturePanels)

        If sel.Keys Then ApplyKeys(sh, s)
        If sel.Hotlist AndAlso s.HotlistEntries > 0 Then s.Hotlist.Write(sh)
        If sel.ColoursAndLayout Then
            sh.SetString(SchemeLibrary.SchemeSetting, SchemeId)
            sh.SetString(LookOptions.SchemeModeSetting, "one")
            WriteLook(sh, s)
            ApplyColumnViews(sh, s)
            sh.SetNode(MasksSetting, ToArray(s.SelectionMasks))
            sh.SetNode(NewFolderSetting, ToArray(s.NewFolderNames))
            If s.OpenClicks IsNot Nothing Then sh.SetString(PanelOptions.OpenClicksSetting, s.OpenClicks)
            If s.SpaceMovesDown.HasValue Then sh.SetFlag(PanelOptions.SpaceMovesSetting, s.SpaceMovesDown.Value)
            If s.YearDigits IsNot Nothing Then sh.SetString(LookOptions.YearSetting, s.YearDigits)
            If s.RightButtonSelects.HasValue Then sh.SetFlag(CommanderWindow.RightButtonSetting, s.RightButtonSelects.Value)
            If s.ShowCommandLine.HasValue Then sh.SetFlag(LookOptions.CommandLineSetting, s.ShowCommandLine.Value)
            If s.ShowStatus.HasValue Then sh.SetFlag(LookOptions.StatusSetting, s.ShowStatus.Value)
            If s.ShowFKeys.HasValue Then sh.SetFlag(LookOptions.FKeysSetting, s.ShowFKeys.Value)
            If s.ShowTabs.HasValue Then sh.SetFlag(LookOptions.TabsSetting, s.ShowTabs.Value)
            If s.ShowHeader.HasValue Then sh.SetFlag(LookOptions.HeaderSetting, s.ShowHeader.Value)
            If s.ShowPath.HasValue Then sh.SetFlag(LookOptions.PathLineSetting, s.ShowPath.Value)
        End If
        If sel.TabsAndWorkspaces Then
            If s.Workspaces.Count > 0 Then
                Dim wsList = WorkspaceList.Read(sh)
                For Each ws In s.Workspaces
                    wsList.Put(ws)
                Next
                wsList.Write(sh)
            End If
            If s.CommandHistory.Count > 0 Then
                Dim cmdHist As New CommandHistory()
                cmdHist.Load(sh)
                For i = s.CommandHistory.Count - 1 To 0 Step -1
                    cmdHist.Add(s.CommandHistory(i))
                Next
                cmdHist.Save(sh)
            End If
            If captureSavedSearches Then
                Dim searchStore As New SavedSearchStore(savedSearchesFile)
                For Each entry In s.SavedSearches
                    If entry IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(entry.Name) AndAlso entry.Query IsNot Nothing Then
                        searchStore.Save(entry.Name, entry.Query.Clone())
                    End If
                Next
            End If
        End If
        Dim read = Counts(s)
        read("at") = DateTime.Now.ToString("yyyy-MM-dd HH:mm", Globalization.CultureInfo.InvariantCulture)
        sh.SetNode(ReadSetting, read)
        sh.SetNode(UndoSetting, undo)
        If sel.AllCoreSelected Then
            sh.SetNode(SnapshotSetting, SnapshotToJson(BuildSnapshot(s)))
        End If

        If capturePanels Then
            Dim historyKept = CInt(sh.GetNumber(CommanderWindow.HistoryKeptSetting, FolderHistory.DefaultKept))
            Dim panels = WindowPanels.Read(pc, windowSlot, historyKept)
            If s.LeftTabItems.Count > 0 Then
                SetTabsFromInfo(panels.Left, s.LeftTabItems, s.LeftActiveTab)
            Else
                SetTabs(panels.Left, s.LeftTabs, s.LeftActiveTab)
            End If
            If s.RightTabItems.Count > 0 Then
                SetTabsFromInfo(panels.Right, s.RightTabItems, s.RightActiveTab)
            Else
                SetTabs(panels.Right, s.RightTabs, s.RightActiveTab)
            End If
            ApplyPanelViewState(panels.Left, s.LeftPanel)
            ApplyPanelViewState(panels.Right, s.RightPanel)
            For i = s.LeftHistory.Count - 1 To 0 Step -1
                panels.Left.History.Add(s.LeftHistory(i))
                panels.Visited.Add(s.LeftHistory(i))
            Next
            For i = s.RightHistory.Count - 1 To 0 Step -1
                panels.Right.History.Add(s.RightHistory(i))
                panels.Visited.Add(s.RightHistory(i))
            Next
            panels.Write(pc, windowSlot)
        End If

        If sel.ColoursAndLayout Then
            Directory.CreateDirectory(Path.GetDirectoryName(schemeFile))
            Sza.AtomicFile.AtomicFile.WriteAllBytes(schemeFile, New Text.UTF8Encoding(False).GetBytes(schemeJson))
        End If
        sh.Save()
        pc.Save()
        Return Nothing
    End Function

    ' The look alone (the first start's "My Total Commander", FILEDO-0471): the scheme file, the font and
    ' the colour rules; choosing the scheme is the caller's. Nothing on success, else the reason.
    Public Shared Function ApplyLook(store As SettingsStore, s As TcSettings) As String
        Dim problem As String = Nothing
        Dim schemeJson = BuildSchemeJson(s, problem)
        If schemeJson Is Nothing Then Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.takeover.schemeFail"), problem)
        WriteLook(store.SharedPart, s)
        Dim schemeFile = Path.Combine(SchemeLibrary.UserFolder(store), SchemeId & ".json")
        Directory.CreateDirectory(Path.GetDirectoryName(schemeFile))
        Sza.AtomicFile.AtomicFile.WriteAllBytes(schemeFile, New Text.UTF8Encoding(False).GetBytes(schemeJson))
        store.SharedPart.Save()
        Return Nothing
    End Function

    ' FILEDO-1536: the column views read become Commander's own views ("tc-view-N", visible), next to the
    ' ones already there. A repeated take-over replaces the earlier tc-view-* ones and nothing else; a key
    ' another view already owns is not given. Undo restores the whole setting from the first snapshot.
    Private Shared Sub ApplyColumnViews(sh As SettingsStore.SettingsFile, s As TcSettings)
        If Not s.ColumnViews.Any(Function(v) v.Taken) Then Return
        Dim current = ColumnViewStore.Load(sh)
        Dim kept = current.Views.Where(Function(v) Not v.Id.StartsWith(TcColumnView.IdPrefix, StringComparison.OrdinalIgnoreCase)).Select(Function(v) v.Clone()).ToList()
        Dim claimed As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each v In kept
            Dim owned = KeyChord.Canonical(v.Shortcut)
            If Not String.IsNullOrEmpty(owned) Then claimed.Add(owned)
        Next
        For Each v In s.ColumnViews.Where(Function(x) x.Taken)
            Dim def As New ColumnViewDef() With {
                .Id = v.Id, .CustomName = v.Title, .Visible = True, .IsBuiltIn = False,
                .SortFieldId = If(String.IsNullOrEmpty(v.SortFieldId), StandardColumnProvider.NameField, v.SortFieldId),
                .SortDescending = v.SortDescending,
                .Columns = v.Columns.Select(Function(c) c.Clone()).ToList()}
            Dim chord = KeyChord.Canonical(v.Shortcut)
            If Not String.IsNullOrEmpty(chord) AndAlso claimed.Add(chord) Then def.Shortcut = chord
            kept.Add(def)
        Next
        Dim merged As New ColumnViewStore(kept)
        merged.Save(sh)
    End Sub

    Private Shared Sub WriteLook(sh As SettingsStore.SettingsFile, s As TcSettings)
        If Not String.IsNullOrWhiteSpace(s.FontName) Then sh.SetString(SchemeLibrary.PanelFontSetting, s.FontName)
        Dim rules As New JsonArray()
        For Each r In s.ColorRules.Where(Function(x) x.NotTaken Is Nothing)
            rules.Add(New JsonObject From {{"search", r.Search}, {"color", Hex(r.Color)}, {"masks", r.Masks}, {"flags", r.Flags}})
        Next
        sh.SetNode(RulesSetting, rules)
        sh.SetFlag(RulesEverywhereSetting, sh.GetFlag(RulesEverywhereSetting, False))
    End Sub

    ' The key part alone (the Keys page reads only the keys): the "mine" layer and the Windows-key
    ' chords offered off. The user's own keys are not touched. The caller saves.
    Public Shared Sub ApplyKeys(sh As SettingsStore.SettingsFile, s As TcSettings)
        Dim mine As New JsonObject()
        Dim offered As New JsonObject()
        For Each k In s.Keys
            If k.Chord Is Nothing OrElse KeyChord.Canonical(k.Chord) Is Nothing OrElse k.ActionId Is Nothing Then Continue For
            If k.Verdict = TcKeyVerdict.Taken OrElse k.Verdict = TcKeyVerdict.Held Then mine(k.Chord) = k.ActionId
            If k.Verdict = TcKeyVerdict.OfferedOff Then offered(k.Chord) = k.ActionId
        Next
        sh.SetNode(KeyMap.MineSetting, mine)
        sh.SetNode(MineOfferedSetting, offered)
    End Sub

    Private Shared Sub SetTabs(state As PanelState, tabs As List(Of String), active As Integer)
        If tabs.Count = 0 Then Return
        state.Tabs.Clear()
        For Each tabFolder In tabs
            state.Tabs.Add(New PanelTab(tabFolder))
        Next
        state.ActiveTab = Math.Max(0, Math.Min(tabs.Count - 1, active))
    End Sub

    Private Shared Sub SetTabsFromInfo(state As PanelState, tabs As List(Of TcTabInfo), active As Integer)
        If tabs.Count = 0 Then Return
        state.Tabs.Clear()
        For Each tabInfo In tabs
            state.Tabs.Add(New PanelTab(tabInfo.Folder, tabInfo.Locked, tabInfo.Caption))
        Next
        state.ActiveTab = Math.Max(0, Math.Min(tabs.Count - 1, active))
    End Sub

    Private Shared Sub ApplyPanelViewState(state As PanelState, view As TcPanelViewState)
        If view Is Nothing Then Return
        If view.ViewMode.HasValue Then
            state.ViewMode = view.ViewMode.Value
            state.ColumnViewId = If(view.ViewMode.Value = PanelViewMode.CustomColumns, If(view.ColumnViewId, ""), "")
        End If
        If view.SortColumn.HasValue Then state.SortColumn = view.SortColumn.Value
        If view.SortDescending.HasValue Then state.SortDescending = view.SortDescending.Value
    End Sub

    ' A list a take-over stored (selection masks, new-folder names), without blanks and repeats.
    Public Shared Function ReadList(file As SettingsStore.SettingsFile, setting As String) As List(Of String)
        Dim a = TryCast(file.GetNode(setting), JsonArray)
        Dim result As New List(Of String)()
        If a Is Nothing Then Return result
        For Each item In a.OfType(Of JsonValue)()
            Dim text As String = Nothing
            If item.TryGetValue(text) AndAlso Not String.IsNullOrWhiteSpace(text) AndAlso
               Not result.Contains(text.Trim(), StringComparer.OrdinalIgnoreCase) Then result.Add(text.Trim())
        Next
        Return result
    End Function

    Private Shared Function ToArray(values As IEnumerable(Of String)) As JsonArray
        Dim a As New JsonArray()
        For Each v In values
            a.Add(JsonValue.Create(v))
        Next
        Return a
    End Function

    Public Shared Function CanUndo(store As SettingsStore) As Boolean
        Return TypeOf store.SharedPart.GetNode(UndoSetting) Is JsonObject
    End Function

    ' Puts back what the last take-over replaced. False when there is nothing to undo.
    Public Shared Function Undo(store As SettingsStore) As Boolean
        Dim undoNode = TryCast(store.SharedPart.GetNode(UndoSetting), JsonObject)
        If undoNode Is Nothing Then Return False
        Dim sh = store.SharedPart
        Dim pc = store.PcPart
        Dim sharedMissing = ReadStringSet(undoNode("sharedMissing"))
        Dim sharedOld = TryCast(undoNode("shared"), JsonObject)
        If sharedOld IsNot Nothing Then
            For Each pair In sharedOld
                If Not sharedMissing.Contains(pair.Key) Then sh.SetNode(pair.Key, pair.Value)
            Next
        End If
        For Each name In sharedMissing
            sh.Remove(name)
        Next
        Dim pcMissing = ReadStringSet(undoNode("pcMissing"))
        Dim pcOld = TryCast(undoNode("pc"), JsonObject)
        If pcOld IsNot Nothing Then
            For Each pair In pcOld
                If Not pcMissing.Contains(pair.Key) Then pc.SetNode(pair.Key, pair.Value)
            Next
        End If
        For Each name In pcMissing
            pc.Remove(name)
        Next
        Dim schemeFile = Path.Combine(SchemeLibrary.UserFolder(store), SchemeId & ".json")
        If undoNode.ContainsKey("schemeFileBase64") OrElse undoNode.ContainsKey("schemeFile") Then
            Dim oldSchemeBase64 As String = Nothing
            Dim oldBase64Value = TryCast(undoNode("schemeFileBase64"), JsonValue)
            Dim oldScheme As String = Nothing
            Dim oldValue = TryCast(undoNode("schemeFile"), JsonValue)
            If oldBase64Value IsNot Nothing AndAlso oldBase64Value.TryGetValue(oldSchemeBase64) Then
                Directory.CreateDirectory(Path.GetDirectoryName(schemeFile))
                Sza.AtomicFile.AtomicFile.WriteAllBytes(schemeFile, Convert.FromBase64String(oldSchemeBase64))
            ElseIf oldValue IsNot Nothing AndAlso oldValue.TryGetValue(oldScheme) Then
                Directory.CreateDirectory(Path.GetDirectoryName(schemeFile))
                Sza.AtomicFile.AtomicFile.WriteAllBytes(schemeFile, New Text.UTF8Encoding(False).GetBytes(oldScheme))
            ElseIf File.Exists(schemeFile) Then
                File.Delete(schemeFile)
            End If
        End If
        Dim savedSearchesFile = Path.Combine(store.Folder, SavedSearchStore.FileName)
        If undoNode.ContainsKey("savedSearchesBase64") Then
            Dim oldSearchesBase64 As String = Nothing
            Dim oldSearchesValue = TryCast(undoNode("savedSearchesBase64"), JsonValue)
            If oldSearchesValue IsNot Nothing AndAlso oldSearchesValue.TryGetValue(oldSearchesBase64) Then
                Directory.CreateDirectory(Path.GetDirectoryName(savedSearchesFile))
                Sza.AtomicFile.AtomicFile.WriteAllBytes(savedSearchesFile, Convert.FromBase64String(oldSearchesBase64))
            ElseIf File.Exists(savedSearchesFile) Then
                File.Delete(savedSearchesFile)
            End If
        End If
        sh.Remove(UndoSetting)
        sh.Save()
        pc.Save()
        Return True
    End Function

    ' Builds or extends the undo snapshot while preserving the pre-first-import baseline for repeated
    ' or partial imports that have not been undone yet (shared settings, scheme file, saved searches, and window slots).
    Private Shared Function BuildUndoSnapshot(sh As SettingsStore.SettingsFile, pc As SettingsStore.SettingsFile,
                                              touchedSharedKeys As IEnumerable(Of String),
                                              schemeFile As String, captureSchemeFile As Boolean,
                                              savedSearchesFile As String, captureSavedSearches As Boolean,
                                              panelsName As String, capturePanels As Boolean) As JsonObject
        Dim existing = TryCast(sh.GetNode(UndoSetting), JsonObject)
        Dim undo = If(existing, New JsonObject())
        Dim sharedOld = TryCast(undo("shared"), JsonObject)
        If sharedOld Is Nothing Then
            sharedOld = New JsonObject()
            undo("shared") = sharedOld
        End If
        Dim sharedMissing = TryCast(undo("sharedMissing"), JsonArray)
        If sharedMissing Is Nothing Then
            sharedMissing = New JsonArray()
            undo("sharedMissing") = sharedMissing
        End If
        Dim sharedMissingSet = ReadStringSet(sharedMissing)
        For Each name In touchedSharedKeys
            If sharedOld.ContainsKey(name) OrElse sharedMissingSet.Contains(name) Then Continue For
            If sh.HasKey(name) Then
                sharedOld(name) = sh.GetNode(name)
            Else
                sharedMissing.Add(JsonValue.Create(name))
                sharedMissingSet.Add(name)
            End If
        Next
        Dim pcOld = TryCast(undo("pc"), JsonObject)
        If pcOld Is Nothing Then
            pcOld = New JsonObject()
            undo("pc") = pcOld
        End If
        Dim pcMissing = TryCast(undo("pcMissing"), JsonArray)
        If pcMissing Is Nothing Then
            pcMissing = New JsonArray()
            undo("pcMissing") = pcMissing
        End If
        If capturePanels Then
            Dim pcMissingSet = ReadStringSet(pcMissing)
            If Not pcOld.ContainsKey(panelsName) AndAlso Not pcMissingSet.Contains(panelsName) Then
                If pc.HasKey(panelsName) Then
                    pcOld(panelsName) = pc.GetNode(panelsName)
                Else
                    pcMissing.Add(JsonValue.Create(panelsName))
                End If
            End If
        End If
        If captureSchemeFile AndAlso Not undo.ContainsKey("schemeFileBase64") AndAlso Not undo.ContainsKey("schemeFile") Then
            undo("schemeFileBase64") = If(File.Exists(schemeFile), JsonValue.Create(Convert.ToBase64String(File.ReadAllBytes(schemeFile))), Nothing)
        End If
        If captureSavedSearches AndAlso Not undo.ContainsKey("savedSearchesBase64") Then
            undo("savedSearchesBase64") = If(File.Exists(savedSearchesFile), JsonValue.Create(Convert.ToBase64String(File.ReadAllBytes(savedSearchesFile))), Nothing)
        End If
        Return undo
    End Function

    Private Shared Function ReadStringSet(node As JsonNode) As HashSet(Of String)
        Dim result As New HashSet(Of String)(StringComparer.Ordinal)
        Dim arr = TryCast(node, JsonArray)
        If arr Is Nothing Then Return result
        For Each item In arr.OfType(Of JsonValue)()
            Dim text As String = Nothing
            If item.TryGetValue(text) AndAlso Not String.IsNullOrEmpty(text) Then result.Add(text)
        Next
        Return result
    End Function

    ' ---- sanitized last-read snapshot and change-only diff (FILEDO-1537) -------------------------

    Public NotInheritable Class TcSnapshotView
        Public Property Number As Integer
        Public Property Hash As String = ""
        Public Property Taken As Boolean
        Public Property Columns As Integer
        Public Property Skipped As Integer
    End Class

    Public NotInheritable Class TcSnapshot
        Public Property Version As Integer = 1
        Public Property HotlistHash As String = ""
        Public Property HotlistEntries As Integer
        Public Property LeftTabsHash As String = ""
        Public Property LeftTabsCount As Integer
        Public Property RightTabsHash As String = ""
        Public Property RightTabsCount As Integer
        Public Property KeysHash As String = ""
        Public ReadOnly Property Colors As New Dictionary(Of String, String)(StringComparer.Ordinal)
        Public Property FontHash As String = ""
        Public Property ColourRulesHash As String = ""
        Public Property ColourRulesCount As Integer
        Public Property SelectionMasksHash As String = ""
        Public Property SelectionMasksCount As Integer
        Public Property NewFolderNamesHash As String = ""
        Public Property NewFolderNamesCount As Integer
        Public Property OpenClicks As String
        Public Property SpaceMovesDown As Boolean?
        Public Property YearDigits As String
        Public Property RightButtonSelects As Boolean?
        Public Property ShowCommandLine As Boolean?
        Public Property ShowStatus As Boolean?
        Public Property ShowFKeys As Boolean?
        Public Property ShowTabs As Boolean?
        Public Property ShowHeader As Boolean?
        Public Property ShowPath As Boolean?
        Public ReadOnly Property ColumnViews As New Dictionary(Of Integer, TcSnapshotView)()
        Public Property AssociationsHash As String = ""
        Public Property LeftPanelHash As String = ""
        Public Property RightPanelHash As String = ""
        Public Property WorkspacesHash As String = ""
        Public Property WorkspacesCount As Integer
        Public Property HistoryHash As String = ""
        Public Property LeftHistoryCount As Integer
        Public Property RightHistoryCount As Integer
        Public Property CommandHistoryCount As Integer
        Public Property SavedSearchesHash As String = ""
        Public Property SavedSearchesCount As Integer
    End Class

    ' Builds a sanitized snapshot containing hashes, counts, colour hex values, and mapped scalar flags.
    ' No private paths, titles, captions, command lines, masks, new-folder names, search names, plugin strings, or raw INI values are stored.
    Public Shared Function BuildSnapshot(s As TcSettings) As TcSnapshot
        Dim inv = Globalization.CultureInfo.InvariantCulture
        Dim snap As New TcSnapshot()
        snap.HotlistEntries = s.HotlistEntries
        snap.HotlistHash = HashLines(s.Hotlist.Lines.Select(Function(l) String.Join("|", CInt(l.Kind).ToString(inv), l.Level.ToString(inv), If(l.Title, ""), If(l.Folder, ""), If(l.KeyLetter, ""))))
        snap.LeftTabsCount = s.LeftTabs.Count
        snap.LeftTabsHash = HashTabs(s.LeftActiveTab, s.LeftTabs, s.LeftTabItems)
        snap.RightTabsCount = s.RightTabs.Count
        snap.RightTabsHash = HashTabs(s.RightActiveTab, s.RightTabs, s.RightTabItems)
        snap.LeftPanelHash = HashPanelView(s.LeftPanel)
        snap.RightPanelHash = HashPanelView(s.RightPanel)
        snap.WorkspacesCount = s.Workspaces.Count
        snap.WorkspacesHash = If(s.Workspaces.Count = 0, "", HashLines(s.Workspaces.Select(Function(w) w.ToJson().ToJsonString())))
        snap.LeftHistoryCount = s.LeftHistory.Count
        snap.RightHistoryCount = s.RightHistory.Count
        snap.CommandHistoryCount = s.CommandHistory.Count
        snap.HistoryHash = If(s.LeftHistory.Count = 0 AndAlso s.RightHistory.Count = 0 AndAlso s.CommandHistory.Count = 0, "",
                              HashLines(s.LeftHistory.Select(Function(x) "L|" & x).
                                        Concat(s.RightHistory.Select(Function(x) "R|" & x)).
                                        Concat(s.CommandHistory.Select(Function(x) "C|" & x))))
        snap.SavedSearchesCount = s.SavedSearches.Count
        snap.SavedSearchesHash = If(s.SavedSearches.Count = 0, "",
                                    HashLines(s.SavedSearches.Select(Function(e) System.Text.Json.JsonSerializer.Serialize(e))))
        snap.KeysHash = HashLines(s.Keys.Select(Function(k) String.Join("|", If(k.TcKey, ""), If(k.Chord, ""), If(k.TcCommand, ""), If(k.ActionId, ""), CInt(k.Verdict).ToString(inv), If(k.Reason, ""))).OrderBy(Function(x) x, StringComparer.Ordinal))
        For Each pair In s.Colors
            snap.Colors(pair.Key) = Hex(pair.Value)
        Next
        snap.FontHash = If(String.IsNullOrWhiteSpace(s.FontName), "", Sha256Text(String.Join("|", s.FontName, s.FontSize.ToString("R", inv), If(s.FontBold, "1", "0"))))
        snap.ColourRulesCount = s.ColorRules.Count
        snap.ColourRulesHash = HashLines(s.ColorRules.Select(Function(r) String.Join("|", If(r.Search, ""), If(r.Saved, "1", "0"), If(r.Masks, ""), If(r.Flags, ""), Hex(r.Color), If(r.NotTakenKey, ""))))
        snap.SelectionMasksCount = s.SelectionMasks.Count
        snap.SelectionMasksHash = If(s.SelectionMasks.Count = 0, "", Sha256Text(String.Join(ChrW(0), s.SelectionMasks.Select(Function(x) If(x, "")))))
        snap.NewFolderNamesCount = s.NewFolderNames.Count
        snap.NewFolderNamesHash = If(s.NewFolderNames.Count = 0, "", Sha256Text(String.Join(ChrW(0), s.NewFolderNames.Select(Function(x) If(x, "")))))
        snap.OpenClicks = s.OpenClicks
        snap.SpaceMovesDown = s.SpaceMovesDown
        snap.YearDigits = s.YearDigits
        snap.RightButtonSelects = s.RightButtonSelects
        snap.ShowCommandLine = s.ShowCommandLine
        snap.ShowStatus = s.ShowStatus
        snap.ShowFKeys = s.ShowFKeys
        snap.ShowTabs = s.ShowTabs
        snap.ShowHeader = s.ShowHeader
        snap.ShowPath = s.ShowPath
        For Each v In s.ColumnViews
            Dim parts As New List(Of String) From {
                String.Join("|", If(v.Title, ""), If(v.Taken, "1", "0"), If(v.Shortcut, ""), If(v.RefusedChord, ""), If(v.RefusedKey, ""),
                            If(v.SortFieldId, ""), If(v.SortDescending, "1", "0"), If(v.SortNotTakenKey, ""))
            }
            For Each c In v.Columns
                parts.Add(String.Join("|", "C", If(c.FieldId, ""), If(c.TitleKey, ""), If(c.Title, ""), CInt(c.Align).ToString(inv),
                                      If(Double.IsNaN(c.WidthDips), "", c.WidthDips.ToString("R", inv))))
            Next
            For Each sk In v.Skipped
                parts.Add(String.Join("|", "S", If(sk.Source, ""), If(sk.ReasonKey, "")))
            Next
            snap.ColumnViews(v.Number) = New TcSnapshotView() With {
                .Number = v.Number,
                .Hash = HashLines(parts),
                .Taken = v.Taken,
                .Columns = Math.Max(0, v.Columns.Count - 1),
                .Skipped = v.Skipped.Count}
        Next
        snap.AssociationsHash = HashLines(s.Associations.Select(Function(a) String.Join("|", If(a.Filter, ""), If(a.Command, ""), CInt(a.Verdict).ToString(inv), If(a.ActionId, ""), If(a.ReasonKey, ""))))
        Return snap
    End Function

    Public Shared Function SnapshotToJson(snap As TcSnapshot) As JsonObject
        Dim inv = Globalization.CultureInfo.InvariantCulture
        Dim colors As New JsonObject()
        For Each pair In snap.Colors.OrderBy(Function(p) p.Key, StringComparer.Ordinal)
            colors(pair.Key) = pair.Value
        Next
        Dim views As New JsonObject()
        For Each pair In snap.ColumnViews.OrderBy(Function(p) p.Key)
            Dim v = pair.Value
            views(pair.Key.ToString(inv)) = New JsonObject From {
                {"hash", v.Hash}, {"taken", v.Taken}, {"columns", v.Columns}, {"skipped", v.Skipped}}
        Next
        Dim scalars As New JsonObject()
        If snap.OpenClicks IsNot Nothing Then scalars("openClicks") = snap.OpenClicks
        If snap.SpaceMovesDown.HasValue Then scalars("spaceMovesDown") = snap.SpaceMovesDown.Value
        If snap.YearDigits IsNot Nothing Then scalars("yearDigits") = snap.YearDigits
        If snap.RightButtonSelects.HasValue Then scalars("rightButtonSelects") = snap.RightButtonSelects.Value
        If snap.ShowCommandLine.HasValue Then scalars("showCommandLine") = snap.ShowCommandLine.Value
        If snap.ShowStatus.HasValue Then scalars("showStatus") = snap.ShowStatus.Value
        If snap.ShowFKeys.HasValue Then scalars("showFKeys") = snap.ShowFKeys.Value
        If snap.ShowTabs.HasValue Then scalars("showTabs") = snap.ShowTabs.Value
        If snap.ShowHeader.HasValue Then scalars("showHeader") = snap.ShowHeader.Value
        If snap.ShowPath.HasValue Then scalars("showPath") = snap.ShowPath.Value
        Return New JsonObject From {
            {"version", snap.Version},
            {"hotlistHash", snap.HotlistHash}, {"hotlistEntries", snap.HotlistEntries},
            {"leftTabsHash", snap.LeftTabsHash}, {"leftTabsCount", snap.LeftTabsCount},
            {"rightTabsHash", snap.RightTabsHash}, {"rightTabsCount", snap.RightTabsCount},
            {"keysHash", snap.KeysHash},
            {"colors", colors},
            {"fontHash", snap.FontHash},
            {"colourRulesHash", snap.ColourRulesHash}, {"colourRulesCount", snap.ColourRulesCount},
            {"selectionMasksHash", snap.SelectionMasksHash}, {"selectionMasksCount", snap.SelectionMasksCount},
            {"newFolderNamesHash", snap.NewFolderNamesHash}, {"newFolderNamesCount", snap.NewFolderNamesCount},
            {"scalars", scalars},
            {"columnViews", views},
            {"associationsHash", snap.AssociationsHash},
            {"leftPanelHash", snap.LeftPanelHash}, {"rightPanelHash", snap.RightPanelHash},
            {"workspacesHash", snap.WorkspacesHash}, {"workspacesCount", snap.WorkspacesCount},
            {"historyHash", snap.HistoryHash},
            {"leftHistoryCount", snap.LeftHistoryCount}, {"rightHistoryCount", snap.RightHistoryCount}, {"commandHistoryCount", snap.CommandHistoryCount},
            {"savedSearchesHash", snap.SavedSearchesHash}, {"savedSearchesCount", snap.SavedSearchesCount}}
    End Function

    Public Shared Function SnapshotFromJson(node As JsonNode) As TcSnapshot
        Dim obj = TryCast(node, JsonObject)
        If obj Is Nothing Then Return Nothing
        Dim version = ReadSnapInt(obj("version"), 0)
        If version <> 1 Then Return Nothing
        Dim snap As New TcSnapshot() With {
            .Version = version,
            .HotlistHash = ReadSnapString(obj("hotlistHash")),
            .HotlistEntries = ReadSnapInt(obj("hotlistEntries"), 0),
            .LeftTabsHash = ReadSnapString(obj("leftTabsHash")),
            .LeftTabsCount = ReadSnapInt(obj("leftTabsCount"), 0),
            .RightTabsHash = ReadSnapString(obj("rightTabsHash")),
            .RightTabsCount = ReadSnapInt(obj("rightTabsCount"), 0),
            .KeysHash = ReadSnapString(obj("keysHash")),
            .FontHash = ReadSnapString(obj("fontHash")),
            .ColourRulesHash = ReadSnapString(obj("colourRulesHash")),
            .ColourRulesCount = ReadSnapInt(obj("colourRulesCount"), 0),
            .SelectionMasksHash = ReadSnapString(obj("selectionMasksHash")),
            .SelectionMasksCount = ReadSnapInt(obj("selectionMasksCount"), 0),
            .NewFolderNamesHash = ReadSnapString(obj("newFolderNamesHash")),
            .NewFolderNamesCount = ReadSnapInt(obj("newFolderNamesCount"), 0),
            .AssociationsHash = ReadSnapString(obj("associationsHash")),
            .LeftPanelHash = ReadSnapString(obj("leftPanelHash")),
            .RightPanelHash = ReadSnapString(obj("rightPanelHash")),
            .WorkspacesHash = ReadSnapString(obj("workspacesHash")),
            .WorkspacesCount = ReadSnapInt(obj("workspacesCount"), 0),
            .HistoryHash = ReadSnapString(obj("historyHash")),
            .LeftHistoryCount = ReadSnapInt(obj("leftHistoryCount"), 0),
            .RightHistoryCount = ReadSnapInt(obj("rightHistoryCount"), 0),
            .CommandHistoryCount = ReadSnapInt(obj("commandHistoryCount"), 0),
            .SavedSearchesHash = ReadSnapString(obj("savedSearchesHash")),
            .SavedSearchesCount = ReadSnapInt(obj("savedSearchesCount"), 0)
        }
        Dim colors = TryCast(obj("colors"), JsonObject)
        If colors IsNot Nothing Then
            For Each pair In colors
                snap.Colors(pair.Key) = ReadSnapString(pair.Value)
            Next
        End If
        Dim scalars = TryCast(obj("scalars"), JsonObject)
        If scalars IsNot Nothing Then
            snap.OpenClicks = ReadSnapNullableString(scalars("openClicks"))
            snap.SpaceMovesDown = ReadSnapNullableBool(scalars("spaceMovesDown"))
            snap.YearDigits = ReadSnapNullableString(scalars("yearDigits"))
            snap.RightButtonSelects = ReadSnapNullableBool(scalars("rightButtonSelects"))
            snap.ShowCommandLine = ReadSnapNullableBool(scalars("showCommandLine"))
            snap.ShowStatus = ReadSnapNullableBool(scalars("showStatus"))
            snap.ShowFKeys = ReadSnapNullableBool(scalars("showFKeys"))
            snap.ShowTabs = ReadSnapNullableBool(scalars("showTabs"))
            snap.ShowHeader = ReadSnapNullableBool(scalars("showHeader"))
            snap.ShowPath = ReadSnapNullableBool(scalars("showPath"))
        End If
        Dim views = TryCast(obj("columnViews"), JsonObject)
        If views IsNot Nothing Then
            For Each pair In views
                Dim num As Integer
                Dim vObj = TryCast(pair.Value, JsonObject)
                If vObj Is Nothing OrElse Not Integer.TryParse(pair.Key, Globalization.NumberStyles.Integer, Globalization.CultureInfo.InvariantCulture, num) Then Continue For
                snap.ColumnViews(num) = New TcSnapshotView() With {
                    .Number = num,
                    .Hash = ReadSnapString(vObj("hash")),
                    .Taken = ReadSnapNullableBool(vObj("taken")).GetValueOrDefault(False),
                    .Columns = ReadSnapInt(vObj("columns"), 0),
                    .Skipped = ReadSnapInt(vObj("skipped"), 0)}
            Next
        End If
        Return snap
    End Function

    Public Shared Function LoadSnapshot(store As SettingsStore) As TcSnapshot
        Return SnapshotFromJson(store.SharedPart.GetNode(SnapshotSetting))
    End Function

    Public Shared Function HasSnapshot(store As SettingsStore) As Boolean
        Return LoadSnapshot(store) IsNot Nothing
    End Function

    Public Shared Sub SaveSnapshot(store As SettingsStore, s As TcSettings)
        store.SharedPart.SetNode(SnapshotSetting, SnapshotToJson(BuildSnapshot(s)))
        store.SharedPart.Save()
    End Sub

    ' Compares a fresh read against the last-read snapshot and returns only changed items.
    ' Falls back to the full preview when no snapshot exists.
    Public Shared Function DiffPreviewLines(s As TcSettings, previous As TcSnapshot, Optional language As String = Nothing) As List(Of String)
        If previous Is Nothing Then Return PreviewLines(s, language)
        Dim current = BuildSnapshot(s)
        Dim t = Function(key As String) CommanderText.T(key, language)
        Dim culture = Globalization.CultureInfo.CurrentCulture
        Dim lines As New List(Of String)()

        If Not String.Equals(current.HotlistHash, previous.HotlistHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.hotlist"), current.HotlistEntries))
        End If
        If Not String.Equals(current.LeftTabsHash, previous.LeftTabsHash, StringComparison.Ordinal) OrElse
           Not String.Equals(current.RightTabsHash, previous.RightTabsHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.tabs"), current.LeftTabsCount, current.RightTabsCount))
        End If
        If Not String.Equals(current.LeftPanelHash, previous.LeftPanelHash, StringComparison.Ordinal) OrElse
           Not String.Equals(current.RightPanelHash, previous.RightPanelHash, StringComparison.Ordinal) Then
            lines.Add(t("tc.diff.panelViews"))
        End If
        If Not String.Equals(current.WorkspacesHash, previous.WorkspacesHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.workspaces"), current.WorkspacesCount))
        End If
        If Not String.Equals(current.HistoryHash, previous.HistoryHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.history"), current.LeftHistoryCount, current.RightHistoryCount, current.CommandHistoryCount))
        End If
        If Not String.Equals(current.SavedSearchesHash, previous.SavedSearchesHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.savedSearches"), current.SavedSearchesCount))
        End If
        If Not String.Equals(current.KeysHash, previous.KeysHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.keys"),
                                    s.Count(TcKeyVerdict.Taken), s.Count(TcKeyVerdict.Held),
                                    s.Count(TcKeyVerdict.OfferedOff), s.Count(TcKeyVerdict.Dropped)))
        End If
        Dim changedRoles = 0
        For Each role In current.Colors.Keys.Union(previous.Colors.Keys, StringComparer.Ordinal)
            Dim curHex As String = Nothing
            Dim prevHex As String = Nothing
            Dim inCur = current.Colors.TryGetValue(role, curHex)
            Dim inPrev = previous.Colors.TryGetValue(role, prevHex)
            If inCur <> inPrev OrElse Not String.Equals(curHex, prevHex, StringComparison.Ordinal) Then changedRoles += 1
        Next
        If changedRoles > 0 Then
            lines.Add(String.Format(culture, t("tc.diff.colours"), changedRoles))
        End If
        If Not String.Equals(current.ColourRulesHash, previous.ColourRulesHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.colourRules"), current.ColourRulesCount))
        End If
        If Not String.Equals(current.FontHash, previous.FontHash, StringComparison.Ordinal) Then
            If String.IsNullOrEmpty(current.FontHash) Then
                lines.Add(t("tc.diff.fontCleared"))
            Else
                lines.Add(String.Format(culture, t("tc.diff.font"), s.FontName))
            End If
        End If
        If Not String.Equals(current.SelectionMasksHash, previous.SelectionMasksHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.masks"), current.SelectionMasksCount))
        End If
        If Not String.Equals(current.NewFolderNamesHash, previous.NewFolderNamesHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.newFolders"), current.NewFolderNamesCount))
        End If

        AddScalarDiff(lines, culture, t, "tc.diff.setting", "row.mouse.clicks", previous.OpenClicks, current.OpenClicks, Function(v) t("mouse.clicks." & v))
        AddBoolDiff(lines, culture, t, "tc.diff.setting", "row.space.moves", previous.SpaceMovesDown, current.SpaceMovesDown, "tc.takeover.on", "tc.takeover.off")
        AddScalarDiff(lines, culture, t, "tc.diff.setting", "row.list.year", previous.YearDigits, current.YearDigits, Function(v) t("list.year." & v))
        AddBoolDiff(lines, culture, t, "tc.diff.setting", "row.mouse.right", previous.RightButtonSelects, current.RightButtonSelects, "mouse.right.select", "mouse.right.menu")
        AddBoolDiff(lines, culture, t, "tc.diff.layout", "row.layout.commandLine", previous.ShowCommandLine, current.ShowCommandLine, "tc.takeover.show", "tc.takeover.hide")
        AddBoolDiff(lines, culture, t, "tc.diff.layout", "row.layout.status", previous.ShowStatus, current.ShowStatus, "tc.takeover.show", "tc.takeover.hide")
        AddBoolDiff(lines, culture, t, "tc.diff.layout", "row.layout.fkeys", previous.ShowFKeys, current.ShowFKeys, "tc.takeover.show", "tc.takeover.hide")
        AddBoolDiff(lines, culture, t, "tc.diff.layout", "row.layout.tabs", previous.ShowTabs, current.ShowTabs, "tc.takeover.show", "tc.takeover.hide")
        AddBoolDiff(lines, culture, t, "tc.diff.layout", "row.layout.header", previous.ShowHeader, current.ShowHeader, "tc.takeover.show", "tc.takeover.hide")
        AddBoolDiff(lines, culture, t, "tc.diff.layout", "row.layout.path", previous.ShowPath, current.ShowPath, "tc.takeover.show", "tc.takeover.hide")

        Dim viewsByNumber = s.ColumnViews.ToDictionary(Function(v) v.Number)
        For Each num In current.ColumnViews.Keys.Union(previous.ColumnViews.Keys).OrderBy(Function(n) n)
            Dim curView As TcSnapshotView = Nothing
            Dim prevView As TcSnapshotView = Nothing
            Dim inCur = current.ColumnViews.TryGetValue(num, curView)
            Dim inPrev = previous.ColumnViews.TryGetValue(num, prevView)
            If inCur AndAlso Not inPrev Then
                Dim v = viewsByNumber(num)
                lines.Add(String.Format(culture, t("tc.diff.viewAdded"), v.Title, Math.Max(0, v.Columns.Count - 1), v.Skipped.Count))
            ElseIf inCur AndAlso inPrev AndAlso Not String.Equals(curView.Hash, prevView.Hash, StringComparison.Ordinal) Then
                Dim v = viewsByNumber(num)
                lines.Add(String.Format(culture, t("tc.diff.viewChanged"), v.Title, Math.Max(0, v.Columns.Count - 1), v.Skipped.Count))
            ElseIf Not inCur AndAlso inPrev Then
                lines.Add(String.Format(culture, t("tc.diff.viewRemoved"), num))
            End If
        Next

        If Not String.Equals(current.AssociationsHash, previous.AssociationsHash, StringComparison.Ordinal) Then
            lines.Add(String.Format(culture, t("tc.diff.assoc"), s.Associations.Count))
        End If
        For Each n In s.NotRead
            lines.Add(String.Format(culture, t("tc.ucmd.notRead"), n))
        Next
        If lines.Count = 0 Then lines.Add(t("tc.diff.none"))
        Return lines
    End Function

    Private Shared Sub AddScalarDiff(lines As List(Of String), culture As Globalization.CultureInfo, t As Func(Of String, String),
                                     fmtKey As String, rowKey As String, prevVal As String, curVal As String, formatValue As Func(Of String, String))
        If String.Equals(prevVal, curVal, StringComparison.Ordinal) Then Return
        Dim display = If(curVal Is Nothing, t("tc.diff.cleared"), formatValue(curVal))
        lines.Add(String.Format(culture, t(fmtKey), t(rowKey), display))
    End Sub

    Private Shared Sub AddBoolDiff(lines As List(Of String), culture As Globalization.CultureInfo, t As Func(Of String, String),
                                   fmtKey As String, rowKey As String, prevVal As Boolean?, curVal As Boolean?, trueKey As String, falseKey As String)
        If prevVal.HasValue = curVal.HasValue AndAlso (Not prevVal.HasValue OrElse prevVal.Value = curVal.Value) Then Return
        Dim display = If(Not curVal.HasValue, t("tc.diff.cleared"), t(If(curVal.Value, trueKey, falseKey)))
        lines.Add(String.Format(culture, t(fmtKey), t(rowKey), display))
    End Sub

    Private Shared Function HashTabs(activeTab As Integer, tabs As List(Of String), items As List(Of TcTabInfo)) As String
        Dim inv = Globalization.CultureInfo.InvariantCulture
        Dim parts As New List(Of String) From {activeTab.ToString(inv)}
        If items IsNot Nothing AndAlso items.Count = tabs.Count AndAlso items.Count > 0 Then
            For Each item In items
                parts.Add(String.Join("|", If(item.Folder, ""), If(item.Locked, "1", "0"), If(item.Caption, "")))
            Next
        Else
            For Each tabFolder In tabs
                parts.Add(If(tabFolder, ""))
            Next
        End If
        Return HashLines(parts)
    End Function

    Private Shared Function HashPanelView(view As TcPanelViewState) As String
        If view Is Nothing OrElse Not view.HasAny Then Return ""
        Dim inv = Globalization.CultureInfo.InvariantCulture
        Return Sha256Text(String.Join("|",
            If(view.ViewMode.HasValue, CInt(view.ViewMode.Value).ToString(inv), ""),
            If(view.ColumnViewId, ""),
            If(view.SortColumn.HasValue, CInt(view.SortColumn.Value).ToString(inv), ""),
            If(view.SortDescending.HasValue, If(view.SortDescending.Value, "1", "0"), "")))
    End Function

    Private Shared Function HashLines(items As IEnumerable(Of String)) As String
        Return Sha256Text(String.Join(vbLf, items))
    End Function

    Private Shared Function Sha256Text(value As String) As String
        Dim bytes = System.Text.Encoding.UTF8.GetBytes(If(value, ""))
        Return Convert.ToHexString(System.Security.Cryptography.SHA256.HashData(bytes)).ToLowerInvariant()
    End Function

    Private Shared Function ReadSnapString(node As JsonNode) As String
        Dim text = ReadSnapNullableString(node)
        Return If(text, "")
    End Function

    Private Shared Function ReadSnapNullableString(node As JsonNode) As String
        Dim v = TryCast(node, JsonValue)
        Dim text As String = Nothing
        If v IsNot Nothing AndAlso v.TryGetValue(text) Then Return text
        Return Nothing
    End Function

    Private Shared Function ReadSnapInt(node As JsonNode, fallback As Integer) As Integer
        Dim v = TryCast(node, JsonValue)
        Dim n As Integer
        If v IsNot Nothing AndAlso v.TryGetValue(n) Then Return n
        Return fallback
    End Function

    Private Shared Function ReadSnapNullableBool(node As JsonNode) As Boolean?
        Dim v = TryCast(node, JsonValue)
        Dim b As Boolean
        If v IsNot Nothing AndAlso v.TryGetValue(b) Then Return b
        Return Nothing
    End Function
End Class
