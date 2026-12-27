Option Strict On
Option Explicit On
Option Infer On

' Resets FileDO Commander's interface or all settings to their defaults while keeping the UI language,
' open folder tabs and personal data (hotlist, pinned folders, workspaces, user commands, saved searches,
' working lists and exchange credentials) intact.
Public NotInheritable Class CommanderReset

    Private Shared ReadOnly InterfaceSharedPrefixes As String() = {
        "look.", "layout.", "colours.", "bars."
    }

    Private Shared ReadOnly InterfaceSharedKeys As HashSet(Of String) = New HashSet(Of String)(StringComparer.Ordinal) From {
        ColumnViewStore.SettingKey,
        CommanderKitHost.NavSetting,
        "panels.icons", "panels.iconsOnNetwork", "panels.showHidden",
        "panels.driveBarDevices", "panels.driveBarDisks", "panels.driveBarNetworkDevices",
        "panels.driveBarPhone", "panels.driveBarReceived", "panels.hideEmptyDrives", "panels.showNetworkDrives",
        "panels.tabCloseButton", "panels.tabDriveLetter", "panels.tabWidth", "panels.imagePreview",
        "thumbnails.tileSize", "thumbnails.captions", "thumbnails.captionLines",
        "thumbnails.autoSwitch", "thumbnails.autoSwitchPercent"
    }

    Private Shared ReadOnly InterfacePcPrefixes As String() = {
        "placement.", "extctl.win."
    }

    Private Shared ReadOnly InterfacePcKeys As HashSet(Of String) = New HashSet(Of String)(StringComparer.Ordinal) From {
        "window.left", "window.top", "window.width", "window.height", "window.state", "window.onTop", "extctl.view"
    }

    Private Shared ReadOnly KeepSharedOnFullReset As HashSet(Of String) = New HashSet(Of String)(StringComparer.Ordinal) From {
        "schemaVersion", "scope",
        FirstStartScreen.ShownSetting,
        Hotlist.SettingName,
        PinnedFolders.Setting,
        WorkspaceList.Setting
    }

    Private Shared ReadOnly KeepPcOnFullResetKeys As HashSet(Of String) = New HashSet(Of String)(StringComparer.Ordinal) From {
        "schemaVersion", "scope",
        "receivedSeenUtc", "receivedOwnSeenUtc",
        "extctl.c1.last", "extctl.c3"
    }

    Private Shared ReadOnly KeepPcOnFullResetPrefixes As String() = {
        "panels.window", "extctl.seen."
    }

    Private Sub New()
    End Sub

    ' Resets visual/interface state (theme to auto, colours, fonts, columns, layout, bars, corners,
    ' panel split/view/sort/widths and window placements). Language, open tabs, keys and operation
    ' settings remain untouched.
    Public Shared Function ResetInterface(window As CommanderWindow) As Boolean
        Dim store = window?.Store
        If store Is Nothing Then Return False

        SharedPrefs.WriteValue(SharedPrefs.ThemeValueName, "auto")

        For Each key In store.SharedPart.Keys()
            If IsInterfaceSharedKey(key) Then store.SharedPart.Remove(key)
        Next

        For Each key In store.PcPart.Keys()
            If IsInterfacePcKey(key) Then store.PcPart.Remove(key)
        Next

        Dim historyKept = PanelOptions.Read(store.SharedPart).HistoryKept
        If window.Slot IsNot Nothing Then
            Dim current = window.CurrentPanels()
            ResetPanelLayout(current)
            store.PcPart.SetNode(WindowPanels.KeyFor(window.Slot.Number), current.ToJson())
        End If
        For Each key In store.PcPart.Keys()
            If Not key.StartsWith("panels.window", StringComparison.Ordinal) Then Continue For
            Dim panels = WindowPanels.FromJson(store.PcPart.GetNode(key), historyKept)
            ResetPanelLayout(panels)
            store.PcPart.SetNode(key, panels.ToJson())
        Next

        Dim bars = If(window.BarSet, New BarLibrary(store.Folder))
        bars.ResetAllToStarters()

        store.SharedPart.Save()
        store.PcPart.Save()
        Return True
    End Function

    ' Resets all Commander settings to defaults (including interface, keys and operation preferences).
    ' Keeps language, open folder tabs, hotlist, pinned folders, workspaces, user commands, saved searches,
    ' working lists, exchange credentials and first-start shown flag.
    Public Shared Function ResetSettings(window As CommanderWindow) As Boolean
        Dim store = window?.Store
        If store Is Nothing Then Return False

        ResetInterface(window)

        For Each key In store.SharedPart.Keys()
            If Not KeepSharedOnFullReset.Contains(key) Then store.SharedPart.Remove(key)
        Next

        For Each key In store.PcPart.Keys()
            If Not ShouldKeepPcOnFullReset(key) Then store.PcPart.Remove(key)
        Next

        CommanderTemp.Choose("")
        SharedPrefs.SetFinishNotice(True)
        SharedPrefs.SetFinishSound(False)

        store.SharedPart.Save()
        store.PcPart.Save()
        Return True
    End Function

    Private Shared Function IsInterfaceSharedKey(key As String) As Boolean
        If InterfaceSharedKeys.Contains(key) Then Return True
        Return InterfaceSharedPrefixes.Any(Function(p) key.StartsWith(p, StringComparison.Ordinal))
    End Function

    Private Shared Function IsInterfacePcKey(key As String) As Boolean
        If InterfacePcKeys.Contains(key) Then Return True
        Return InterfacePcPrefixes.Any(Function(p) key.StartsWith(p, StringComparison.Ordinal))
    End Function

    Private Shared Function ShouldKeepPcOnFullReset(key As String) As Boolean
        If KeepPcOnFullResetKeys.Contains(key) Then Return True
        Return KeepPcOnFullResetPrefixes.Any(Function(p) key.StartsWith(p, StringComparison.Ordinal))
    End Function

    Private Shared Sub ResetPanelLayout(panels As WindowPanels)
        If panels Is Nothing Then Return
        panels.Stacked = False
        panels.Ratio = 0.5
        ResetOnePanel(panels.Left)
        ResetOnePanel(panels.Right)
    End Sub

    Private Shared Sub ResetOnePanel(panel As PanelState)
        If panel Is Nothing Then Return
        panel.ViewMode = PanelViewMode.Full
        panel.ColumnViewId = ""
        panel.SortColumn = PanelColumn.Name
        panel.SortDescending = False
        panel.ColumnWidths(0) = Double.NaN
        panel.ColumnWidths(1) = Double.NaN
        panel.ColumnWidths(2) = Double.NaN
    End Sub

End Class
