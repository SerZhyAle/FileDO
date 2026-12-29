Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.RegularExpressions

' How sizes are written in the panels.
Public Enum SizeFormat
    Bytes = 0
    Kilobytes = 1
    Megabytes = 2
    AsFits = 3
End Enum

' The look choices of the Settings pages of the Look group (FILEDO-0466): the setting names in the
' shared settings file, their shipped values and the readers. The Commander window applies them in
' ApplyLook; the pages write them. Colours and file colour rules keep their own names (FILEDO-0403).
Public NotInheritable Class LookOptions

    Public Const SchemeModeSetting As String = "look.schemeMode"     ' "one" | "two"
    Public Const SchemeLightSetting As String = "look.schemeLight"
    Public Const SchemeDarkSetting As String = "look.schemeDark"
    Public Const ClassicDialogsSetting As String = "look.classicDialogs"
    Public Const FontSizeSetting As String = "look.panelFontSize"    ' points, 0 = as Windows
    Public Const FontBoldSetting As String = "look.panelFontBold"
    Public Const WindowFontSetting As String = "look.windowFont"
    Public Const RowHeightSetting As String = "look.rowHeight"       ' "normal" | "dense"
    Public Const ZebraSetting As String = "look.zebra"               ' "scheme" | "on" | "off"
    Public Const FolderMarkSetting As String = "look.folderMark"     ' "scheme" | "brackets" | "none"
    Public Const ExtColumnSetting As String = "look.extColumn"
    Public Const DotsInRootsSetting As String = "look.dotsInRoots"
    Public Const SizeFormatSetting As String = "look.sizeFormat"     ' "bytes" | "k" | "m" | "auto"
    Public Const YearSetting As String = "look.year"                 ' "4" | "2"
    Public Const IconsOnNetworkSetting As String = "panels.iconsOnNetwork"
    Public Const MenuSetting As String = "layout.menu"
    Public Const DriveBarSetting As String = "layout.driveBar"       ' "panel" | "shared" | "none"
    Public Const PathLineSetting As String = "layout.path"
    Public Const TabsSetting As String = "layout.tabs"
    Public Const HeaderSetting As String = "layout.header"
    Public Const StatusSetting As String = "layout.status"
    Public Const CommandLineSetting As String = "layout.commandLine"
    Public Const FKeysSetting As String = "layout.fkeys"
    Public Const JobsStripLinesSetting As String = "layout.jobsStripLines"   ' 0 = auto (hide when empty), 1..6 = fixed
    Public Const FlatSetting As String = "layout.flat"
    Public Const ReadoutsPlaceSetting As String = "layout.readouts"       ' "off" | "title" | "status"
    Public Const ReadoutTimeSetting As String = "layout.readouts.time"
    Public Const ReadoutCpuSetting As String = "layout.readouts.cpu"
    Public Const ReadoutMemorySetting As String = "layout.readouts.memory"
    Public Const ReadoutNetworkSetting As String = "layout.readouts.network"

    Public Shared ReadOnly FontSizes As Integer() = {8, 9, 10, 11, 12, 13, 14, 16, 18, 20, 24}

    Public Property FontSize As Integer
    Public Property FontBold As Boolean
    Public Property WindowFont As String = ""
    Public Property Dense As Boolean
    Public Property Zebra As String = "scheme"
    Public Property FolderMark As String = "scheme"
    Public Property ExtColumn As Boolean = True
    Public Property DotsInRoots As Boolean
    Public Property Sizes As SizeFormat = SizeFormat.Bytes
    Public Property ShortYear As Boolean
    Public Property IconsOnNetwork As Boolean = True
    Public Property ShowMenu As Boolean = True
    Public Property DriveBar As String = "panel"
    Public Property ShowPath As Boolean = True
    Public Property ShowTabs As Boolean = True
    Public Property ShowHeader As Boolean = True
    Public Property ShowStatus As Boolean = True
    Public Property ShowCommandLine As Boolean = True
    Public Property ShowFKeys As Boolean = True
    Public Property JobsStripLines As Integer
    Public Property Flat As Boolean
    Public Property ClassicDialogs As Boolean
    Public Property ReadoutsPlace As String = "off"
    Public Property ReadoutTime As Boolean = True
    Public Property ReadoutCpu As Boolean = True
    Public Property ReadoutMemory As Boolean = True
    Public Property ReadoutNetwork As Boolean = True

    Public ReadOnly Property HasAnyReadout As Boolean
        Get
            Return ReadoutsPlace <> "off" AndAlso (ReadoutTime OrElse ReadoutCpu OrElse ReadoutMemory OrElse ReadoutNetwork)
        End Get
    End Property

    Public ReadOnly Property ReadoutsInTitle As Boolean
        Get
            Return HasAnyReadout AndAlso ReadoutsPlace = "title"
        End Get
    End Property

    Public ReadOnly Property ReadoutsInStatus As Boolean
        Get
            Return HasAnyReadout AndAlso ReadoutsPlace = "status"
        End Get
    End Property

    Public Shared Function Read(file As SettingsStore.SettingsFile) As LookOptions
        Dim size = CInt(Math.Max(0, Math.Min(72, file.GetNumber(FontSizeSetting, 0))))
        Return New LookOptions With {
            .FontSize = size,
            .FontBold = file.GetFlag(FontBoldSetting, False),
            .WindowFont = file.GetString(WindowFontSetting, ""),
            .Dense = file.GetString(RowHeightSetting, "normal") = "dense",
            .Zebra = OneOf(file.GetString(ZebraSetting), "scheme", "on", "off"),
            .FolderMark = OneOf(file.GetString(FolderMarkSetting), "scheme", "brackets", "none"),
            .ExtColumn = file.GetFlag(ExtColumnSetting, True),
            .DotsInRoots = file.GetFlag(DotsInRootsSetting, False),
            .Sizes = ParseSizes(file.GetString(SizeFormatSetting)),
            .ShortYear = file.GetString(YearSetting, "4") = "2",
            .IconsOnNetwork = file.GetFlag(IconsOnNetworkSetting, True),
            .ShowMenu = file.GetFlag(MenuSetting, True),
            .DriveBar = OneOf(file.GetString(DriveBarSetting), "panel", "shared", "none"),
            .ShowPath = file.GetFlag(PathLineSetting, True),
            .ShowTabs = file.GetFlag(TabsSetting, True),
            .ShowHeader = file.GetFlag(HeaderSetting, True),
            .ShowStatus = file.GetFlag(StatusSetting, True),
            .ShowCommandLine = file.GetFlag(CommandLineSetting, True),
            .ShowFKeys = file.GetFlag(FKeysSetting, True),
            .JobsStripLines = CInt(Math.Max(0, Math.Min(CommanderWindow.StripMaxLines, Math.Floor(file.GetNumber(JobsStripLinesSetting, 0))))),
            .Flat = file.GetFlag(FlatSetting, False),
            .ClassicDialogs = file.GetFlag(ClassicDialogsSetting, False),
            .ReadoutsPlace = OneOf(file.GetString(ReadoutsPlaceSetting), "off", "title", "status"),
            .ReadoutTime = file.GetFlag(ReadoutTimeSetting, True),
            .ReadoutCpu = file.GetFlag(ReadoutCpuSetting, True),
            .ReadoutMemory = file.GetFlag(ReadoutMemorySetting, True),
            .ReadoutNetwork = file.GetFlag(ReadoutNetworkSetting, True)}
    End Function

    ' The value when it is one of the allowed ones, else the first (the shipped one).
    Private Shared Function OneOf(value As String, ParamArray allowed As String()) As String
        Return If(allowed.Contains(value), value, allowed(0))
    End Function

    Public Shared Function ParseSizes(value As String) As SizeFormat
        Select Case value
            Case "k" : Return SizeFormat.Kilobytes
            Case "m" : Return SizeFormat.Megabytes
            Case "auto" : Return SizeFormat.AsFits
            Case Else : Return SizeFormat.Bytes
        End Select
    End Function

    Public Shared Function SizeText(size As Long, format As SizeFormat, culture As CultureInfo) As String
        Dim units = PanelCounts.SizeUnits(culture)
        Select Case format
            Case SizeFormat.Kilobytes
                Return (size \ 1024 + If(size Mod 1024 = 0, 0, 1)).ToString("N0", culture) & units(1)
            Case SizeFormat.Megabytes
                Return (size / 1048576.0).ToString("N1", culture) & units(2)
            Case SizeFormat.AsFits
                If size < 1000 Then Return size.ToString("N0", culture)
                Dim value = size / 1024.0
                Dim unit = 1
                While value >= 1000 AndAlso unit < units.Length - 1
                    value /= 1024.0
                    unit += 1
                End While
                Return value.ToString(If(value < 100, "N1", "N0"), culture) & units(unit)
            Case Else
                Return size.ToString("N0", culture)
        End Select
    End Function

    ' The culture the date column is written with: the panel's own, with a 2- or 4-digit year.
    Public Shared Function DateCulture(culture As CultureInfo, shortYear As Boolean) As CultureInfo
        Dim copy = DirectCast(culture.Clone(), CultureInfo)
        copy.DateTimeFormat.ShortDatePattern = Regex.Replace(copy.DateTimeFormat.ShortDatePattern, "y+", If(shortYear, "yy", "yyyy"))
        Return copy
    End Function

    ' The size one step up (direction > 0) or down the list from current, which may be any stored number.
    ' 0 (as in Windows) stands for 9 pt, and a step onto 9 pt is kept as 0. At an end, current stays.
    Public Shared Function StepFontSize(current As Integer, direction As Integer) As Integer
        Const asWindows As Integer = 9
        Dim now = If(current <= 0, asWindows, current)
        Dim wanted = If(direction > 0,
                        FontSizes.Where(Function(s) s > now).DefaultIfEmpty(now).First(),
                        FontSizes.Where(Function(s) s < now).DefaultIfEmpty(now).Last())
        If wanted = now Then Return current
        Return If(wanted = asWindows, 0, wanted)
    End Function

    ' A point size as DIPs that still grows with the Windows text size; 0 = the Windows text size.
    Public Shared Function FontDips(points As Integer) As Double
        If points <= 0 Then Return SystemFonts.MessageFontSize
        Return Math.Round(points * 4.0 / 3.0 * (SystemFonts.MessageFontSize / 12.0), 2)
    End Function

End Class
