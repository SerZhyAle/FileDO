Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Windows
Imports System.Windows.Media
Imports Microsoft.Win32
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' IKitHost implementation for FileDO's WPF shell over Localization, ThemePalette, ShellSettings, and GlyphProvenance.
Public NotInheritable Class FileDoKitHost
    Implements IKitHost
    Implements IDisposable

    Private NotInheritable Class InstalledParts
        Implements IInstalledParts

        Public ReadOnly Property SetId As String Implements IInstalledParts.SetId
            Get
                Return If(PackagingInfo.IsPackaged(), "packaged", "unpackaged")
            End Get
        End Property

        Public Function Has(partId As String) As Boolean Implements IInstalledParts.Has
            Select Case partId
                Case "unpackaged" : Return Not PackagingInfo.IsPackaged()
                Case "packaged" : Return PackagingInfo.IsPackaged()
                Case Else : Return True
            End Select
        End Function
    End Class

    Private ReadOnly _strings As IKitStrings = New FileDoKitStrings()
    Private ReadOnly _parts As IInstalledParts = New InstalledParts()
    Private ReadOnly _listStates As New Dictionary(Of String, ListState)(StringComparer.Ordinal)
    Private ReadOnly _fontFamilyName As String = ResolveUiFontFamily()
    Private _lastHighContrast As Boolean = SystemParameters.HighContrast
    Private _lastTextScale As Double = ReadTextScaleFactor()
    Private _disposed As Boolean

    Friend Property ThemeOverride As String = Nothing
    Friend Property HighContrastOverride As Boolean? = Nothing
    Friend Property TimingSink As Action(Of String, KitTimingKind, Double) = Nothing

    Public Sub New()
        AddHandler SystemEvents.UserPreferenceChanged, AddressOf OnUserPreferenceChanged
    End Sub

    Public ReadOnly Property Strings As IKitStrings Implements IKitHost.Strings
        Get
            Return _strings
        End Get
    End Property

    Public ReadOnly Property LanguageCode As String Implements IKitHost.LanguageCode
        Get
            Return ShellSettings.Language()
        End Get
    End Property

    Public ReadOnly Property UiCulture As CultureInfo Implements IKitHost.UiCulture
        Get
            Try
                Return New CultureInfo(LanguageCode)
            Catch
                Return CultureInfo.InvariantCulture
            End Try
        End Get
    End Property

    Public ReadOnly Property IsRightToLeft As Boolean Implements IKitHost.IsRightToLeft
        Get
            Return Localization.IsRightToLeft(LanguageCode)
        End Get
    End Property

    Public ReadOnly Property FontFamilyName As String Implements IKitHost.FontFamilyName
        Get
            Return _fontFamilyName
        End Get
    End Property

    Public Event LanguageChanged As EventHandler Implements IKitHost.LanguageChanged

    Public Function Palette() As KitPalette Implements IKitHost.Palette
        Dim isDark = ThemePalette.ResolveIsDark(ThemeOverride)
        Return ThemePalette.Build(isDark, IsHighContrast)
    End Function

    Public ReadOnly Property IsHighContrast As Boolean Implements IKitHost.IsHighContrast
        Get
            If HighContrastOverride.HasValue Then Return HighContrastOverride.Value
            Return SystemParameters.HighContrast
        End Get
    End Property

    Public Event ThemeChanged As EventHandler Implements IKitHost.ThemeChanged

    Public Function Metrics() As KitMetrics Implements IKitHost.Metrics
        Return KitMetrics.ForProfile(Profile, ReadTextScaleFactor())
    End Function

    Public ReadOnly Property Profile As KitProfile Implements IKitHost.Profile
        Get
            Return KitProfile.Compact
        End Get
    End Property

    Public Event ScaleChanged As EventHandler Implements IKitHost.ScaleChanged

    Public ReadOnly Property Parts As IInstalledParts Implements IKitHost.Parts
        Get
            Return _parts
        End Get
    End Property

    Public Event PartsChanged As EventHandler Implements IKitHost.PartsChanged

    Public Function OpenAsset(logicalName As String) As Stream Implements IKitHost.OpenAsset
        Return GlyphProvenance.OpenAsset(logicalName)
    End Function

    Public Shared HelpIndexOpenerForTest As Action(Of String) = Nothing

    Public Shared Function EnsureKitSession(ByRef hostOut As FileDoKitHost, ByRef ownsHost As Boolean,
                                            Optional jobCtrl As JobSessionController = Nothing,
                                            Optional dmCtrl As DiskManagerController = Nothing) As KitCatalog
        If KitApp.Host IsNot Nothing AndAlso TypeOf KitApp.Host Is FileDoKitHost AndAlso KitApp.Catalog IsNot Nothing Then
            hostOut = DirectCast(KitApp.Host, FileDoKitHost)
            ownsHost = False
            Return KitApp.Catalog
        End If
        hostOut = New FileDoKitHost()
        ownsHost = True
        Dim cat = ShellWindowSpec.CreateCatalog(hostOut, jobCtrl, dmCtrl)
        KitApp.Ensure(hostOut, cat)
        WpfControlKit.ApplyDialogStyleOverrides(Application.Current?.Resources)
        Return cat
    End Function

    Public Function HelpExists(surfaceId As String, anchor As String) As Boolean Implements IKitHost.HelpExists
        If String.IsNullOrWhiteSpace(surfaceId) Then Return False
        Dim element = NormalizeAnchor(anchor)
        Dim target = Help.Resolve(surfaceId, element)
        If target Is Nothing OrElse String.IsNullOrEmpty(target.HelpId) Then Return False
        Return Not String.Equals(target.HelpId, Help.IndexId, StringComparison.OrdinalIgnoreCase) AndAlso
               (String.IsNullOrEmpty(element) OrElse target.Anchor <> "")
    End Function

    Public Sub OpenHelp(surfaceId As String, anchor As String) Implements IKitHost.OpenHelp
        Dim norm = Help.NormalizeSurfaceId(surfaceId)
        If String.Equals(norm, Help.IndexId, StringComparison.OrdinalIgnoreCase) Then
            OpenHelpIndex()
            Return
        End If
        Help.Open(IntPtr.Zero, norm, NormalizeAnchor(anchor))
    End Sub

    Public Sub OpenHelpIndex()
        Dim target = Help.Address(Help.IndexTarget())
        If HelpIndexOpenerForTest IsNot Nothing Then
            HelpIndexOpenerForTest(target)
            Return
        End If
        Help.OpenIndex(IntPtr.Zero)
    End Sub

    Private Shared Function NormalizeAnchor(anchor As String) As String
        If String.IsNullOrWhiteSpace(anchor) Then Return Nothing
        Dim a = anchor.Trim()
        If String.Equals(a, "help", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(a, "e-help", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        If a.StartsWith("e-", StringComparison.Ordinal) Then Return a.Substring(2)
        Return a
    End Function

    Public Function LoadNavState(contextKey As String) As NavState Implements IKitHost.LoadNavState
        Dim result As New NavState With {
            .LastPageId = ShellSettings.LastPage(),
            .Pages = New Dictionary(Of String, PageState)(StringComparer.Ordinal),
            .Sections = New Dictionary(Of String, Boolean)(StringComparer.Ordinal),
            .RailWidthUnits = ShellSettings.RailWidthUnits(contextKey)
        }
        Dim collapsed = ShellSettings.CollapsedGroups()
        For Each key In collapsed
            If Not String.IsNullOrEmpty(key) Then result.Sections(key) = False
        Next
        Dim settingsState As New PageState With {
            .Groups = New Dictionary(Of String, Boolean)(StringComparer.Ordinal),
            .AnchorOffset = 0.0
        }
        For Each gid In New String() {"appearance", "history", "startup", "windows", "context-menu", "context-menu-folders"}
            settingsState.Groups(gid) = ShellSettings.SettingsGroupExpanded(gid)
        Next
        Dim vpOffset As Integer = 0
        settingsState.AnchorId = ShellSettings.SettingsViewport(vpOffset)
        settingsState.AnchorOffset = vpOffset
        result.Pages("rail_job_settings") = settingsState
        Return result
    End Function

    Public Sub SaveNavState(contextKey As String, state As NavState) Implements IKitHost.SaveNavState
        If state Is Nothing Then Return
        ShellSettings.SetRailWidthUnits(contextKey, state.RailWidthUnits)
        If Not String.IsNullOrWhiteSpace(state.LastPageId) Then
            ShellSettings.SetLastPage(state.LastPageId)
        End If
        If state.Sections IsNot Nothing Then
            Dim collapsed As New List(Of String)()
            For Each kv In state.Sections
                If Not kv.Value AndAlso Not String.IsNullOrEmpty(kv.Key) Then collapsed.Add(kv.Key)
            Next
            ShellSettings.SetCollapsedGroups(collapsed)
        End If
        Dim settingsPage As PageState = Nothing
        If state.Pages IsNot Nothing AndAlso state.Pages.TryGetValue("rail_job_settings", settingsPage) AndAlso settingsPage IsNot Nothing Then
            If settingsPage.Groups IsNot Nothing Then
                For Each kv In settingsPage.Groups
                    ShellSettings.SetSettingsGroupExpanded(kv.Key, kv.Value)
                Next
            End If
            If Not String.IsNullOrEmpty(settingsPage.AnchorId) Then
                ShellSettings.SaveSettingsViewport(settingsPage.AnchorId, CInt(Math.Round(settingsPage.AnchorOffset)))
            End If
        End If
    End Sub

    Public Function LoadListState(contextKey As String, listId As String) As ListState Implements IKitHost.LoadListState
        Dim key = If(contextKey, "") & "|" & If(listId, "")
        Dim found As ListState = Nothing
        If _listStates.TryGetValue(key, found) Then Return found
        Dim json = ShellSettings.ListStateJson(key)
        If String.IsNullOrEmpty(json) Then Return Nothing
        Try
            found = System.Text.Json.JsonSerializer.Deserialize(Of ListState)(json)
        Catch ex As System.Text.Json.JsonException
            ShellLog.Write("list state " & key, ex)
            Return Nothing
        End Try
        _listStates(key) = found
        Return found
    End Function

    Public Sub SaveListState(contextKey As String, listId As String, state As ListState) Implements IKitHost.SaveListState
        If state Is Nothing Then Return
        Dim key = If(contextKey, "") & "|" & If(listId, "")
        _listStates(key) = state
        ShellSettings.SetListStateJson(key, System.Text.Json.JsonSerializer.Serialize(state))
    End Sub

    Public Function LoadPlacement(placementKey As String) As KitPlacement Implements IKitHost.LoadPlacement
        Dim empty As New KitPlacement With {.IsEmpty = True}
        If String.IsNullOrWhiteSpace(placementKey) Then Return empty
        Dim p = ShellSettings.LoadPlacementOf(placementKey)
        If Not p.HasValue Then Return empty
        Return New KitPlacement With {
            .IsEmpty = False,
            .Left = p.X,
            .Top = p.Y,
            .Width = p.Width,
            .Height = p.Height,
            .Maximized = p.Maximized
        }
    End Function

    Public Sub SavePlacement(placementKey As String, placement As KitPlacement) Implements IKitHost.SavePlacement
        If String.IsNullOrWhiteSpace(placementKey) OrElse placement Is Nothing OrElse placement.IsEmpty Then Return
        ShellSettings.SavePlacementOf(placementKey, placement.Left, placement.Top, placement.Width, placement.Height, placement.Maximized, 96)
    End Sub

    Public Function SearchMatches(query As String, caption As String, hint As String,
                                  options As IEnumerable(Of String)) As Boolean Implements IKitHost.SearchMatches
        If String.IsNullOrWhiteSpace(query) Then Return True
        Dim q = query.Trim()
        Dim cmp = UiCulture.CompareInfo
        If Not String.IsNullOrEmpty(caption) AndAlso cmp.IndexOf(caption, q, CompareOptions.IgnoreCase) >= 0 Then Return True
        If Not String.IsNullOrEmpty(hint) AndAlso cmp.IndexOf(hint, q, CompareOptions.IgnoreCase) >= 0 Then Return True
        If options IsNot Nothing Then
            For Each opt In options
                If Not String.IsNullOrEmpty(opt) AndAlso cmp.IndexOf(opt, q, CompareOptions.IgnoreCase) >= 0 Then Return True
            Next
        End If
        Return False
    End Function

    Public Function TimingBegin() As Long Implements IKitHost.TimingBegin
        Return Stopwatch.GetTimestamp()
    End Function

    Public Sub TimingComplete(name As String, kind As KitTimingKind, startTicks As Long) Implements IKitHost.TimingComplete
        Dim elapsedMs = (Stopwatch.GetTimestamp() - startTicks) * 1000.0 / Stopwatch.Frequency
        TimingSink?.Invoke(name, kind, elapsedMs)
    End Sub

    Public Sub ApplyTitleBar(hwnd As IntPtr) Implements IKitHost.ApplyTitleBar
        ThemePalette.ApplyTitleBar(hwnd, ThemePalette.ResolveIsDark(ThemeOverride))
    End Sub

    Public Sub EnableModelessKeyboard(window As Window) Implements IKitHost.EnableModelessKeyboard
        ' Pure WPF process: no WinForms ElementHost interop needed.
    End Sub

    Public Sub PrepareDialog(dialogHwnd As IntPtr, ownerHwnd As IntPtr) Implements IKitHost.PrepareDialog
        ThemePalette.ApplyTitleBar(dialogHwnd, ThemePalette.ResolveIsDark(ThemeOverride))
    End Sub

    Public Function IdentityInk(name As String) As Color? Implements IKitHost.IdentityInk
        Return ThemePalette.IdentityInk(name, ThemePalette.ResolveIsDark(ThemeOverride), IsHighContrast)
    End Function

    Public Sub NotifyThemeChanged()
        RaiseEvent ThemeChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub NotifyLanguageChanged()
        RaiseEvent LanguageChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub NotifyPartsChanged()
        RaiseEvent PartsChanged(Me, EventArgs.Empty)
    End Sub

    Private Sub OnUserPreferenceChanged(sender As Object, e As UserPreferenceChangedEventArgs)
        Dim hcNow = SystemParameters.HighContrast
        If hcNow <> _lastHighContrast Then
            _lastHighContrast = hcNow
            RaiseEvent ThemeChanged(Me, EventArgs.Empty)
        ElseIf String.Equals(ShellSettings.ThemeChoice(), "auto", StringComparison.OrdinalIgnoreCase) Then
            RaiseEvent ThemeChanged(Me, EventArgs.Empty)
        End If
        Dim tsNow = ReadTextScaleFactor()
        If Math.Abs(tsNow - _lastTextScale) > 0.001 Then
            _lastTextScale = tsNow
            RaiseEvent ScaleChanged(Me, EventArgs.Empty)
        End If
    End Sub

    Private Shared Function ReadTextScaleFactor() As Double
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\Microsoft\Accessibility")
                If k IsNot Nothing Then
                    Dim v = k.GetValue("TextScaleFactor")
                    If TypeOf v Is Integer Then
                        Dim pct = CInt(v)
                        If pct >= 100 AndAlso pct <= 225 Then Return pct / 100.0
                    End If
                End If
            End Using
        Catch
        End Try
        Return 1.0
    End Function

    Private Shared Function ResolveUiFontFamily() As String
        For Each f In Fonts.SystemFontFamilies
            If String.Equals(f.Source, "Segoe UI Variable Text", StringComparison.OrdinalIgnoreCase) Then
                Return "Segoe UI Variable Text"
            End If
        Next
        Return "Segoe UI"
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        RemoveHandler SystemEvents.UserPreferenceChanged, AddressOf OnUserPreferenceChanged
    End Sub

End Class
