Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.Json.Nodes

' The panel choices of the Settings pages of the Panels group (FILEDO-0467): the setting names in the
' shared settings file, their shipped values and the readers. The Commander window applies them in
' ApplyPanelOptions; the pages write them.
Public NotInheritable Class PanelOptions

    Public Const ReopenSetting As String = "panels.reopenTabs"
    Public Const TabWidthSetting As String = "panels.tabWidth"                ' characters
    Public Const TabCloseSetting As String = "panels.tabCloseButton"
    Public Const TabDriveSetting As String = "panels.tabDriveLetter"
    Public Const LockedNewTabSetting As String = "panels.lockedOpensNewTab"
    Public Const NewTabPlaceSetting As String = "panels.newTabPlace"          ' "next" | "end"
    Public Const HistoryShownSetting As String = "panels.historyShown"
    Public Const FrequentSetting As String = "panels.frequentFolders"
    Public Const DriveChangeSetting As String = "panels.driveChange"          ' "root" | "last"
    Public Const SpaceMovesSetting As String = "panels.spaceMovesDown"
    Public Const SpaceCountsSetting As String = "panels.spaceCountsFolder"
    Public Const IconClickSetting As String = "panels.iconClickSelects"
    Public Const OpenClicksSetting As String = "panels.openClicks"            ' "double" | "single"
    Public Const MasksSetting As String = "panels.selectionMasks"             ' array of patterns
    Public Const QuickKeysSetting As String = "panels.quickSearchKeys"        ' "letters" | "alt" | "ctrlalt"
    Public Const QuickMatchSetting As String = "panels.quickSearchMatch"      ' "start" | "any"
    Public Const HideEmptyDrivesSetting As String = "panels.hideEmptyDrives"
    Public Const NetworkDrivesSetting As String = "panels.showNetworkDrives"
    ' The places beyond drives on the drive bar and its menu (FILEDO-0457); all shown unless turned off.
    Public Const DriveBarDisksSetting As String = "panels.driveBarDisks"
    Public Const DriveBarNetworkSetting As String = "panels.driveBarNetworkDevices"
    Public Const DriveBarPhoneSetting As String = "panels.driveBarPhone"
    Public Const DriveBarReceivedSetting As String = "panels.driveBarReceived"
    Public Const DriveBarDevicesSetting As String = "panels.driveBarDevices"
    Public Const WatchSetting As String = "panels.watchFolders"               ' "local" | "all" | "never"
    Public Const NeverWatchSetting As String = "panels.neverWatched"          ' folders or drives, ";" between
    Public Const WaitingAfterSetting As String = "panels.waitingAfterSeconds"
    Public Const ImagePreviewSetting As String = "panels.imagePreview"
    ' FILEDO-0712 (M4 P04): thumbnail panel view backing settings (Settings UI page is P12 FILEDO-0718).
    Public Const ThumbnailTileSizeSetting As String = "thumbnails.tileSize"
    Public Const ThumbnailCaptionLinesSetting As String = "thumbnails.captionLines"
    Public Const ThumbnailAutoSwitchSetting As String = "thumbnails.autoSwitch"
    Public Const ThumbnailAutoSwitchThresholdSetting As String = "thumbnails.autoSwitchPercent"
    ' FILEDO-0713 (M4 P06): F3 routing and second viewer/editor backing settings (Settings UI page is P12 FILEDO-0718).
    Public Const SecondViewerSetting As String = "open.viewerAlt"
    Public Const SecondEditorSetting As String = "open.editorAlt"
    Public Const DocReaderSetting As String = "open.docReader"
    Public Const FmsWinPathSetting As String = "open.fmsWinPath"
    Public Const MediaViewFallbackSetting As String = "open.mediaViewFallback" ' "viewer" | "windows"

    Public Const DefaultTabWidth As Integer = 32
    Public Const DefaultWaitingAfter As Double = 0.4
    Public Const DefaultNetworkWait As Integer = 10
    Public Const DefaultThumbnailTileSize As Integer = 128
    Public Const MinThumbnailTileSize As Integer = 48
    Public Const MaxThumbnailTileSize As Integer = 512
    Public Const DefaultThumbnailCaptionLines As Integer = 2
    Public Const MinThumbnailCaptionLines As Integer = 0
    Public Const MaxThumbnailCaptionLines As Integer = 3
    Public Const DefaultThumbnailAutoSwitchPercent As Integer = 60

    Public Shared ReadOnly TabWidths As Integer() = {16, 24, 32, 48, 64}
    Public Shared ReadOnly HistoryShownCounts As Integer() = {10, 16, 26, 40, 60}
    Public Shared ReadOnly HistoryKeptCounts As Integer() = {50, 100, 200, 500}
    Public Shared ReadOnly WaitingAfterChoices As Double() = {0.4, 1, 2, 5}
    Public Shared ReadOnly NetworkWaitChoices As Integer() = {5, 10, 20, 30, 60}

    Public Property Reopen As Boolean = True
    Public Property TabWidth As Integer = DefaultTabWidth
    Public Property TabClose As Boolean
    Public Property TabDrive As Boolean
    Public Property LockedOpensNewTab As Boolean = True
    Public Property NewTabAtEnd As Boolean
    Public Property HistoryShown As Integer = FolderHistory.DefaultShown
    Public Property HistoryKept As Integer = FolderHistory.DefaultKept
    Public Property Frequent As Boolean = True
    Public Property DriveToLastFolder As Boolean
    Public Property RightButtonMarks As Boolean = True
    Public Property ImagePreview As Boolean = True
    Public Property SpaceMovesDown As Boolean = True
    Public Property SpaceCountsFolder As Boolean = True
    Public Property IconClickSelects As Boolean = True
    Public Property SingleClickOpens As Boolean
    Public Property QuickKeys As String = "letters"
    Public Property MatchAnyPart As Boolean
    Public Property HideEmptyDrives As Boolean = True
    Public Property NetworkDrives As Boolean = True
    Public Property Watch As String = "local"
    Public Property NeverWatched As String = ""
    Public Property WaitingAfterSeconds As Double = DefaultWaitingAfter
    Public Property GiveUpSeconds As Double = DefaultNetworkWait
    Public Property ThumbnailTileSize As Integer = DefaultThumbnailTileSize
    Public Property ThumbnailCaptionLines As Integer = DefaultThumbnailCaptionLines
    Public Property ThumbnailAutoSwitchEnabled As Boolean
    Public Property ThumbnailAutoSwitchThresholdPercent As Integer = DefaultThumbnailAutoSwitchPercent
    Public Property SecondViewerPath As String = ""
    Public Property SecondEditorPath As String = ""
    Public Property DocReaderPath As String = ""
    Public Property FmsWinPath As String = ""
    Public Property MediaViewFallback As String = "viewer"

    Public Shared Function Read(file As SettingsStore.SettingsFile) As PanelOptions
        Dim giveUp = Clamp(file.GetNumber(CommanderWindow.NetworkWaitSetting, DefaultNetworkWait), 2, 120)
        Return New PanelOptions With {
            .Reopen = file.GetFlag(ReopenSetting, True),
            .TabWidth = CInt(Clamp(file.GetNumber(TabWidthSetting, DefaultTabWidth), 8, 120)),
            .TabClose = file.GetFlag(TabCloseSetting, False),
            .TabDrive = file.GetFlag(TabDriveSetting, False),
            .LockedOpensNewTab = file.GetFlag(LockedNewTabSetting, True),
            .NewTabAtEnd = file.GetString(NewTabPlaceSetting, "next") = "end",
            .HistoryShown = CInt(Clamp(file.GetNumber(HistoryShownSetting, FolderHistory.DefaultShown), 1, 200)),
            .HistoryKept = CInt(Clamp(file.GetNumber(CommanderWindow.HistoryKeptSetting, FolderHistory.DefaultKept), 1, 2000)),
            .Frequent = file.GetFlag(FrequentSetting, True),
            .DriveToLastFolder = file.GetString(DriveChangeSetting, "root") = "last",
            .RightButtonMarks = file.GetFlag(CommanderWindow.RightButtonSetting, True),
            .ImagePreview = file.GetFlag(ImagePreviewSetting, True),
            .SpaceMovesDown = file.GetFlag(SpaceMovesSetting, True),
            .SpaceCountsFolder = file.GetFlag(SpaceCountsSetting, True),
            .IconClickSelects = file.GetFlag(IconClickSetting, True),
            .SingleClickOpens = file.GetString(OpenClicksSetting, "double") = "single",
            .QuickKeys = OneOf(file.GetString(QuickKeysSetting), "letters", "alt", "ctrlalt"),
            .MatchAnyPart = file.GetString(QuickMatchSetting, "start") = "any",
            .HideEmptyDrives = file.GetFlag(HideEmptyDrivesSetting, True),
            .NetworkDrives = file.GetFlag(NetworkDrivesSetting, True),
            .Watch = OneOf(file.GetString(WatchSetting), "local", "all", "never"),
            .NeverWatched = file.GetString(NeverWatchSetting, ""),
            .GiveUpSeconds = giveUp,
            .WaitingAfterSeconds = Clamp(file.GetNumber(WaitingAfterSetting, DefaultWaitingAfter), 0.1, giveUp - 0.5),
            .ThumbnailTileSize = CInt(Clamp(file.GetNumber(ThumbnailTileSizeSetting, DefaultThumbnailTileSize), MinThumbnailTileSize, MaxThumbnailTileSize)),
            .ThumbnailCaptionLines = If(file.GetFlag(SettingsPageThumbnails.KeyCaptions, True),
                CInt(Clamp(file.GetNumber(ThumbnailCaptionLinesSetting, DefaultThumbnailCaptionLines), MinThumbnailCaptionLines, MaxThumbnailCaptionLines)), 0),
            .ThumbnailAutoSwitchEnabled = file.GetFlag(ThumbnailAutoSwitchSetting, False),
            .ThumbnailAutoSwitchThresholdPercent = CInt(Clamp(file.GetNumber(ThumbnailAutoSwitchThresholdSetting, DefaultThumbnailAutoSwitchPercent), 1, 100)),
            .SecondViewerPath = file.GetString(SecondViewerSetting, ""),
            .SecondEditorPath = file.GetString(SecondEditorSetting, ""),
            .DocReaderPath = file.GetString(DocReaderSetting, ""),
            .FmsWinPath = file.GetString(FmsWinPathSetting, ""),
            .MediaViewFallback = OneOf(file.GetString(MediaViewFallbackSetting), "viewer", "windows")}
    End Function

    Private Shared Function Clamp(value As Double, low As Double, high As Double) As Double
        If Double.IsNaN(value) Then Return low
        Return Math.Max(low, Math.Min(high, value))
    End Function

    Private Shared Function OneOf(value As String, ParamArray allowed As String()) As String
        Return If(allowed.Contains(value), value, allowed(0))
    End Function

    ' ---- the saved selection masks ------------------------------------------------------------------

    Public Shared Function ReadMasks(file As SettingsStore.SettingsFile) As List(Of String)
        Dim result As New List(Of String)()
        Dim a = TryCast(file.GetNode(MasksSetting), JsonArray)
        If a Is Nothing Then Return result
        For Each item In a
            Try
                Dim mask = item?.GetValue(Of String)()
                If Not String.IsNullOrWhiteSpace(mask) Then result.Add(mask.Trim())
            Catch
            End Try
        Next
        Return result
    End Function

    ' What a mask question offers: the owner's saved masks, then those taken over from Total Commander.
    Public Shared Function OfferedMasks(file As SettingsStore.SettingsFile) As List(Of String)
        Return ReadMasks(file).Concat(TcTakeover.ReadList(file, TcTakeover.MasksSetting)).Distinct(StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    ' One mask per line in the settings page; empty lines and repeats are dropped.
    Public Shared Sub WriteMasks(file As SettingsStore.SettingsFile, text As String)
        Dim a As New JsonArray()
        For Each line In MaskLines(text)
            a.Add(JsonValue.Create(line))
        Next
        file.SetNode(MasksSetting, a)
    End Sub

    Public Shared Function MaskLines(text As String) As List(Of String)
        Return If(text, "").Split({vbCr(0), vbLf(0)}, StringSplitOptions.RemoveEmptyEntries).
            Select(Function(l) l.Trim()).Where(Function(l) l.Length > 0).Distinct(StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    Public Shared Function Number(value As Double) As String
        Return value.ToString(CultureInfo.InvariantCulture)
    End Function

End Class
