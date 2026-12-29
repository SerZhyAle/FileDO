Option Strict On
Option Explicit On
Option Infer On

Imports System.Runtime.InteropServices
Imports System.Windows
Imports System.Windows.Media
Imports Microsoft.Win32
Imports Sza.UiKit.Host
Imports Sza.UiKit.Theme

' The sole module in filedo_wpf allowed to construct System.Windows.Media.Color values.
' Mirrors the FileDO light, dark, high-contrast, and program.* identity tones from filedo_win_vb/Theme.vb.
' Mode resolution, high-contrast priority, and KitPalette construction are backed by Sza.UiKit.Theme.KitPaletteBridge.
Public Module ThemePalette

    Private Const DwmwaUseImmersiveDarkMode As Integer = 20
    Private Const DwmwaUseImmersiveDarkModeLegacy As Integer = 19

    <DllImport("dwmapi.dll")>
    Private Function DwmSetWindowAttribute(hwnd As IntPtr, attr As Integer, ByRef attrValue As Integer, attrSize As Integer) As Integer
    End Function

    Private ReadOnly GroupHues As New Dictionary(Of String, Color())(StringComparer.Ordinal) From {
        {"program.check", New Color() {Color.FromRgb(&H15, &H65, &HC0), Color.FromRgb(&H64, &HB5, &HF6)}},
        {"program.tidy", New Color() {Color.FromRgb(&H0, &H79, &H6B), Color.FromRgb(&H4D, &HB6, &HAC)}},
        {"program.copy", New Color() {Color.FromRgb(&H0, &H69, &H7A), Color.FromRgb(&H4D, &HD0, &HE1)}},
        {"program.erase", New Color() {Color.FromRgb(&HBF, &H36, &HC), Color.FromRgb(&HFF, &H8A, &H65)}},
        {"program.protect", New Color() {Color.FromRgb(&H8A, &H5C, &H10), Color.FromRgb(&HE3, &HB3, &H41)}},
        {"program.disks", New Color() {Color.FromRgb(&H7B, &H1F, &HA2), Color.FromRgb(&HCE, &H93, &HD8)}},
        {"program.history", New Color() {Color.FromRgb(&H39, &H49, &HAB), Color.FromRgb(&H9F, &HA8, &HDA)}},
        {"program.command", New Color() {Color.FromRgb(&HAD, &H14, &H57), Color.FromRgb(&HF4, &H8F, &HB1)}},
        {"program.app", New Color() {Color.FromRgb(&H54, &H6E, &H7A), Color.FromRgb(&H90, &HA4, &HAE)}}
    }

    Private ReadOnly LightOverrides As IReadOnlyDictionary(Of String, Color) = BuildLightOverrides()
    Private ReadOnly DarkOverrides As IReadOnlyDictionary(Of String, Color) = BuildDarkOverrides()
    Private ReadOnly Bridge As New KitPaletteBridge(
        themeRoleOverrides:=New Dictionary(Of String, IReadOnlyDictionary(Of String, Color))(StringComparer.OrdinalIgnoreCase) From {
            {"light", LightOverrides},
            {"dark", DarkOverrides}
        })

    Public Function SystemPrefersDark() As Boolean
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\Microsoft\Windows\CurrentVersion\Themes\Personalize")
                If k IsNot Nothing Then
                    Dim v = k.GetValue("AppsUseLightTheme")
                    If TypeOf v Is Integer Then Return CInt(v) = 0
                End If
            End Using
        Catch
        End Try
        Return False
    End Function

    Public Function ResolveThemeMode(Optional themeOverride As String = Nothing) As KitThemeMode
        Dim choice As String = If(String.IsNullOrEmpty(themeOverride), SharedPrefs.ThemeChoice(), themeOverride)
        Return KitPaletteBridge.ParseMode(choice)
    End Function

    Public Function ResolveThemeName(Optional themeOverride As String = Nothing, Optional isHighContrast As Boolean = False) As String
        Return KitPaletteBridge.ResolveThemeName(ResolveThemeMode(themeOverride), Not SystemPrefersDark(), isHighContrast)
    End Function

    Public Function ResolveIsDark(Optional themeOverride As String = Nothing) As Boolean
        Return String.Equals(ResolveThemeName(themeOverride, False), "dark", StringComparison.Ordinal)
    End Function

    Public Function BuildForMode(themeOverride As String, isHighContrast As Boolean) As KitPalette
        Return BuildTheme(ResolveThemeName(themeOverride, isHighContrast))
    End Function

    Public Function Build(isDark As Boolean, isHighContrast As Boolean) As KitPalette
        Return BuildTheme(If(isHighContrast, "contrast", If(isDark, "dark", "light")))
    End Function

    Public Function PaletteBridge() As KitPaletteBridge
        Return Bridge
    End Function

    Private Function BuildTheme(themeName As String) As KitPalette
        If String.Equals(themeName, "contrast", StringComparison.OrdinalIgnoreCase) Then
            Dim hcIsDark As Boolean = False
            Dim hcOverrides = BuildHighContrastOverrides(hcIsDark)
            Dim hcBridge As New KitPaletteBridge(
                themeRoleOverrides:=New Dictionary(Of String, IReadOnlyDictionary(Of String, Color))(StringComparer.OrdinalIgnoreCase) From {
                    {"contrast", hcOverrides}
                })
            Dim pal = hcBridge.PaletteFor("contrast")
            If pal.IsDark = hcIsDark Then Return pal
            Return New KitPalette(hcIsDark, True, hcOverrides)
        End If
        Return Bridge.PaletteFor(themeName)
    End Function

    Private Function BuildHighContrastOverrides(ByRef hcIsDark As Boolean) As IReadOnlyDictionary(Of String, Color)
        Dim hcWin = SystemColors.WindowColor
        Dim hcText = SystemColors.WindowTextColor
        Dim hcCtrl = SystemColors.ControlColor
        Dim hcBase As New Dictionary(Of String, Color)(18, StringComparer.Ordinal) From {
            {"SurfaceWindow", hcWin},
            {"SurfaceRaised", hcWin},
            {"SurfaceSunken", hcWin},
            {"SurfaceSelected", SystemColors.HighlightColor},
            {"Control", hcCtrl},
            {"ControlHover", hcCtrl},
            {"ControlPressed", hcCtrl},
            {"Border", hcText},
            {"TextPrimary", hcText},
            {"TextMuted", hcText},
            {"TextDisabled", SystemColors.GrayTextColor},
            {"Accent", SystemColors.HighlightColor},
            {"AccentInk", SystemColors.HighlightTextColor},
            {"Link", SystemColors.HotTrackColor},
            {"Info", hcText},
            {"Success", hcText},
            {"Warning", hcText},
            {"Danger", hcText}
        }
        hcIsDark = RelativeLuminance(hcWin) < 0.5
        Return KitPalette.HighContrastBase(hcBase)
    End Function

    Private Function BuildDarkOverrides() As IReadOnlyDictionary(Of String, Color)
        Dim surfaceWindow = Color.FromRgb(10, 15, 10)
        Dim surfaceRaised = Color.FromRgb(19, 28, 20)
        Dim surfaceSunken = Color.FromRgb(15, 22, 16)
        Dim border = Color.FromRgb(38, 46, 39)
        Dim textPrimary = Color.FromRgb(241, 245, 238)
        Dim textMuted = Color.FromRgb(148, 160, 140)
        Dim accent = Color.FromRgb(63, 185, 80)
        Dim accentInk = Color.FromRgb(4, 19, 12)
        Dim control = KitPalette.Blend(textPrimary, surfaceRaised, 0.04)
        Return New Dictionary(Of String, Color)(18, StringComparer.Ordinal) From {
            {"SurfaceWindow", surfaceWindow},
            {"SurfaceRaised", surfaceRaised},
            {"SurfaceSunken", surfaceSunken},
            {"SurfaceSelected", KitPalette.Blend(accent, surfaceSunken, 0.22)},
            {"Control", control},
            {"ControlHover", KitPalette.Blend(textPrimary, control, 0.08)},
            {"ControlPressed", KitPalette.Blend(textPrimary, control, 0.15)},
            {"Border", border},
            {"TextPrimary", textPrimary},
            {"TextMuted", textMuted},
            {"TextDisabled", KitPalette.Blend(surfaceSunken, textMuted, 0.2)},
            {"Accent", accent},
            {"AccentInk", accentInk},
            {"Link", accent},
            {"Info", Color.FromRgb(100, 181, 246)},
            {"Success", Color.FromRgb(129, 199, 132)},
            {"Warning", Color.FromRgb(255, 183, 77)},
            {"Danger", Color.FromRgb(239, 83, 80)}
        }
    End Function

    Private Function BuildLightOverrides() As IReadOnlyDictionary(Of String, Color)
        Dim lWindow = Color.FromRgb(238, 243, 234)
        Dim lRaised = Color.FromRgb(255, 255, 255)
        Dim lSunken = Color.FromRgb(228, 236, 223)
        Dim lBorder = Color.FromRgb(214, 223, 208)
        Dim lText = Color.FromRgb(22, 33, 15)
        Dim lMuted = Color.FromRgb(87, 98, 76)
        Dim lAccent = Color.FromRgb(38, 122, 48)
        Dim lAccentInk = Color.FromRgb(255, 255, 255)
        Return New Dictionary(Of String, Color)(18, StringComparer.Ordinal) From {
            {"SurfaceWindow", lWindow},
            {"SurfaceRaised", lRaised},
            {"SurfaceSunken", lSunken},
            {"SurfaceSelected", KitPalette.Blend(lAccent, lSunken, 0.14)},
            {"Control", lRaised},
            {"ControlHover", KitPalette.Blend(lText, lRaised, 0.07)},
            {"ControlPressed", KitPalette.Blend(lText, lRaised, 0.14)},
            {"Border", lBorder},
            {"TextPrimary", lText},
            {"TextMuted", lMuted},
            {"TextDisabled", KitPalette.Blend(lSunken, lMuted, 0.2)},
            {"Accent", lAccent},
            {"AccentInk", lAccentInk},
            {"Link", lAccent},
            {"Info", Color.FromRgb(21, 101, 192)},
            {"Success", Color.FromRgb(46, 125, 50)},
            {"Warning", Color.FromRgb(224, 101, 0)},
            {"Danger", Color.FromRgb(211, 47, 47)}
        }
    End Function

    Public Function IdentityInk(name As String, isDark As Boolean, isHighContrast As Boolean) As Color?
        If String.IsNullOrEmpty(name) Then Return Nothing
        If isHighContrast Then Return SystemColors.WindowTextColor
        Dim pair As Color() = Nothing
        If GroupHues.TryGetValue(name, pair) Then
            Return If(isDark, pair(1), pair(0))
        End If
        Return Nothing
    End Function

    Public Sub ApplyTitleBar(hwnd As IntPtr, isDark As Boolean)
        If hwnd = IntPtr.Zero Then Return
        Dim val As Integer = If(isDark, 1, 0)
        Try
            If DwmSetWindowAttribute(hwnd, DwmwaUseImmersiveDarkMode, val, Marshal.SizeOf(Of Integer)()) <> 0 Then
                DwmSetWindowAttribute(hwnd, DwmwaUseImmersiveDarkModeLegacy, val, Marshal.SizeOf(Of Integer)())
            End If
        Catch
        End Try
    End Sub

    Public ReadOnly MenuIconTone As Color = Color.FromRgb(&H80, &H80, &H80)
    Public ReadOnly AppIconPlate As Color = Color.FromRgb(38, 122, 48)

    Public ReadOnly Property AppIconInk As Color
        Get
            Dim white = Color.FromRgb(255, 255, 255)
            Return If(ContrastRatio(white, AppIconPlate) >= 3.0, white, Color.FromRgb(&H1F, &H1F, &H1F))
        End Get
    End Property

    Public Function ContrastRatio(a As Color, b As Color) As Double
        Dim l1 = RelativeLuminance(a)
        Dim l2 = RelativeLuminance(b)
        Return (Math.Max(l1, l2) + 0.05) / (Math.Min(l1, l2) + 0.05)
    End Function

    Public Function FrozenBrush(c As Color) As SolidColorBrush
        Dim br As New SolidColorBrush(c)
        br.Freeze()
        Return br
    End Function

    Public Function FallbackBrush(role As String) As Brush
        Select Case role
            Case "SurfaceRaised" : Return Brushes.Transparent
            Case "AccentInk" : Return Brushes.White
            Case "TextPrimary" : Return Brushes.Black
            Case Else : Return Brushes.Gray
        End Select
    End Function

    Public Function MatchesDominantThemeRgb(r As Byte, g As Byte, b As Byte, isDark As Boolean) As Boolean
        Dim now = Build(isDark, False)
        Dim was = Build(Not isDark, False)
        Dim onCurrent = NearRgb(r, g, b, now.ColorOf("SurfaceWindow")) OrElse
                        NearRgb(r, g, b, now.ColorOf("SurfaceRaised")) OrElse
                        NearRgb(r, g, b, now.ColorOf("SurfaceSunken"))
        Dim onOpposite = NearRgb(r, g, b, was.ColorOf("SurfaceWindow")) OrElse
                         NearRgb(r, g, b, was.ColorOf("SurfaceRaised"))
        Return onCurrent AndAlso Not onOpposite
    End Function

    Public Function BrushMatchesRole(b As Brush, isDark As Boolean, ParamArray roles As String()) As Boolean
        Dim solid = TryCast(b, SolidColorBrush)
        If solid Is Nothing Then Return False
        Dim pal = Build(isDark, False)
        For Each role In roles
            If NearRgb(solid.Color.R, solid.Color.G, solid.Color.B, pal.ColorOf(role)) Then Return True
        Next
        Return False
    End Function

    Public Function DescribeBrush(b As Brush) As String
        Dim solid = TryCast(b, SolidColorBrush)
        If solid Is Nothing Then Return If(b Is Nothing, "<null>", b.GetType().Name)
        Return $"#{solid.Color.R:X2}{solid.Color.G:X2}{solid.Color.B:X2}"
    End Function

    Private Function NearRgb(r As Byte, g As Byte, b As Byte, target As Color) As Boolean
        Return Math.Abs(CInt(r) - CInt(target.R)) <= 10 AndAlso
               Math.Abs(CInt(g) - CInt(target.G)) <= 10 AndAlso
               Math.Abs(CInt(b) - CInt(target.B)) <= 10
    End Function

    Private Function RelativeLuminance(c As Color) As Double
        Return 0.2126 * Linear(c.R) + 0.7152 * Linear(c.G) + 0.0722 * Linear(c.B)
    End Function

    Private Function Linear(channel As Byte) As Double
        Dim s = channel / 255.0
        Return If(s <= 0.04045, s / 12.92, Math.Pow((s + 0.055) / 1.055, 2.4))
    End Function

End Module
