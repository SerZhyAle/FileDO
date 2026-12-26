Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Windows.Media
Imports Microsoft.Win32
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model

' Commander's host for the shared window kit (FILEDO-0465), built like FileDO's own (filedo_wpf\FileDoKitHost.vb)
' but over Commander's settings store: the kit's words in the five languages, glyphs, theme and high
' contrast following Commander (FileDO's one language and light/dark value), the remembered page, group
' state, scroll and rail width in the shared part, window placement in the per-PC part, page help
' through FileDO's help pages, and page timings to a timing sink.
Public NotInheritable Class CommanderKitHost
    Implements IKitHost
    Implements IDisposable

    Private NotInheritable Class AllParts
        Implements IInstalledParts

        Public ReadOnly Property SetId As String Implements IInstalledParts.SetId
            Get
                Return "unpackaged"
            End Get
        End Property

        Public Function Has(partId As String) As Boolean Implements IInstalledParts.Has
            Return True
        End Function
    End Class

    Public Const NavSetting As String = "settingsWindow.nav"
    Public Const PlacementPrefix As String = "placement."
    Public Const HelpBase As String = "https://serzhyale.github.io/FileDO/help/"

    Private _store As SettingsStore
    Private ReadOnly _strings As New CommanderKitStrings()
    Private ReadOnly _parts As New AllParts()
    Private ReadOnly _fontFamilyName As String = ResolveUiFontFamily()
    Private _lastHighContrast As Boolean = SystemParameters.HighContrast
    Private _disposed As Boolean

    ' Where page timings go (name, kind, milliseconds); Nothing drops them.
    Friend Property TimingSink As Action(Of String, KitTimingKind, Double)
    Public Sub New(store As SettingsStore)
        _store = store
        AddHandler SystemEvents.UserPreferenceChanged, AddressOf OnUserPreferenceChanged
    End Sub

    Public ReadOnly Property Store As SettingsStore
        Get
            Return _store
        End Get
    End Property

    ' The settings folder moved under the running program (FILEDO-0471).
    Friend Sub UseStore(store As SettingsStore)
        _store = store
    End Sub

    Public ReadOnly Property Strings As IKitStrings Implements IKitHost.Strings
        Get
            Return _strings
        End Get
    End Property

    Public ReadOnly Property LanguageCode As String Implements IKitHost.LanguageCode
        Get
            Return SharedPrefs.Language()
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
            Return False
        End Get
    End Property

    Public ReadOnly Property FontFamilyName As String Implements IKitHost.FontFamilyName
        Get
            Return _fontFamilyName
        End Get
    End Property

    Public Event LanguageChanged As EventHandler Implements IKitHost.LanguageChanged
    Public Event ThemeChanged As EventHandler Implements IKitHost.ThemeChanged
    Public Event ScaleChanged As EventHandler Implements IKitHost.ScaleChanged
    Public Event PartsChanged As EventHandler Implements IKitHost.PartsChanged

    Public Function Palette() As KitPalette Implements IKitHost.Palette
        Return ThemePalette.Build(ThemePalette.ResolveIsDark(), IsHighContrast)
    End Function

    Public ReadOnly Property IsHighContrast As Boolean Implements IKitHost.IsHighContrast
        Get
            Return SystemParameters.HighContrast
        End Get
    End Property

    Public Function Metrics() As KitMetrics Implements IKitHost.Metrics
        Return KitMetrics.ForProfile(Profile, ReadTextScaleFactor())
    End Function

    Public ReadOnly Property Profile As KitProfile Implements IKitHost.Profile
        Get
            Return KitProfile.Compact
        End Get
    End Property

    Public ReadOnly Property Parts As IInstalledParts Implements IKitHost.Parts
        Get
            Return _parts
        End Get
    End Property

    ' The glyphs are FileDO's vendored catalog files, embedded as "FileDOCommander.glyphs.<file>".
    Public Function OpenAsset(logicalName As String) As Stream Implements IKitHost.OpenAsset
        If String.IsNullOrWhiteSpace(logicalName) Then Return Nothing
        Dim norm = logicalName.Replace("\"c, "/"c).TrimStart("/"c)
        If Not norm.StartsWith("glyphs/", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        Dim name = "FileDOCommander.glyphs." & norm.Substring("glyphs/".Length)
        Return GetType(CommanderKitHost).Assembly.GetManifestResourceStream(name)
    End Function

    ' ---- help: FileDO's help resolver, with one surface per Settings page ----

    Private Shared Function HelpElement(anchor As String) As String
        Dim a = If(anchor, "").Trim()
        If a.StartsWith("e-", StringComparison.Ordinal) Then a = a.Substring(2)
        Return If(String.Equals(a, "help", StringComparison.OrdinalIgnoreCase), Nothing, a)
    End Function

    Public Function HelpExists(surfaceId As String, anchor As String) As Boolean Implements IKitHost.HelpExists
        If String.IsNullOrWhiteSpace(surfaceId) Then Return False
        Dim element = HelpElement(anchor)
        Dim target = Help.Resolve(surfaceId, element)
        Return target.HelpId <> Help.IndexId AndAlso (String.IsNullOrEmpty(element) OrElse target.Anchor <> "")
    End Function

    Public Sub OpenHelp(surfaceId As String, anchor As String) Implements IKitHost.OpenHelp
        Help.Open(IntPtr.Zero, surfaceId, HelpElement(anchor), language:=LanguageCode)
    End Sub

    Public Shared Sub OpenAddress(address As String)
        Try
            Process.Start(New ProcessStartInfo(address) With {.UseShellExecute = True})
        Catch
            ' No browser answered: nothing more to do from a settings row.
        End Try
    End Sub

    ' ---- remembered state: page, groups, scroll, rail width (shared part); placement (per-PC part) ----

    Public Function LoadNavState(contextKey As String) As NavState Implements IKitHost.LoadNavState
        Dim result As New NavState With {
            .Pages = New Dictionary(Of String, PageState)(StringComparer.Ordinal),
            .Sections = New Dictionary(Of String, Boolean)(StringComparer.Ordinal)
        }
        Dim node = TryCast(_store.SharedPart.GetNode(NavSetting), JsonObject)
        If node Is Nothing Then Return result
        Try
            result.LastPageId = node("lastPage")?.GetValue(Of String)()
            Dim width = node("railWidth")
            If width IsNot Nothing Then result.RailWidthUnits = CInt(width.GetValue(Of Double)())
            Dim sections = TryCast(node("sections"), JsonObject)
            If sections IsNot Nothing Then
                For Each kv In sections
                    If kv.Value IsNot Nothing Then result.Sections(kv.Key) = kv.Value.GetValue(Of Boolean)()
                Next
            End If
            Dim pages = TryCast(node("pages"), JsonObject)
            If pages IsNot Nothing Then
                For Each kv In pages
                    Dim p = TryCast(kv.Value, JsonObject)
                    If p Is Nothing Then Continue For
                    Dim state As New PageState With {.Groups = New Dictionary(Of String, Boolean)(StringComparer.Ordinal)}
                    Dim groups = TryCast(p("groups"), JsonObject)
                    If groups IsNot Nothing Then
                        For Each g In groups
                            If g.Value IsNot Nothing Then state.Groups(g.Key) = g.Value.GetValue(Of Boolean)()
                        Next
                    End If
                    state.AnchorId = p("anchor")?.GetValue(Of String)()
                    Dim offset = p("offset")
                    If offset IsNot Nothing Then state.AnchorOffset = offset.GetValue(Of Double)()
                    result.Pages(kv.Key) = state
                Next
            End If
        Catch
            ' A value of the wrong kind reads as nothing remembered.
        End Try
        Return result
    End Function

    Public Sub SaveNavState(contextKey As String, state As NavState) Implements IKitHost.SaveNavState
        If state Is Nothing Then Return
        Dim node As New JsonObject()
        If Not String.IsNullOrWhiteSpace(state.LastPageId) Then node("lastPage") = state.LastPageId
        node("railWidth") = state.RailWidthUnits
        Dim sections As New JsonObject()
        If state.Sections IsNot Nothing Then
            For Each kv In state.Sections
                sections(kv.Key) = kv.Value
            Next
        End If
        node("sections") = sections
        Dim pages As New JsonObject()
        If state.Pages IsNot Nothing Then
            For Each kv In state.Pages
                If kv.Value Is Nothing Then Continue For
                Dim p As New JsonObject()
                Dim groups As New JsonObject()
                If kv.Value.Groups IsNot Nothing Then
                    For Each g In kv.Value.Groups
                        groups(g.Key) = g.Value
                    Next
                End If
                p("groups") = groups
                If Not String.IsNullOrEmpty(kv.Value.AnchorId) Then p("anchor") = kv.Value.AnchorId
                p("offset") = kv.Value.AnchorOffset
                pages(kv.Key) = p
            Next
        End If
        node("pages") = pages
        _store.SharedPart.SetNode(NavSetting, node)
        SaveQuietly(_store.SharedPart)
    End Sub

    Public Function LoadListState(contextKey As String, listId As String) As ListState Implements IKitHost.LoadListState
        Return Nothing
    End Function

    Public Sub SaveListState(contextKey As String, listId As String, state As ListState) Implements IKitHost.SaveListState
    End Sub

    Public Function LoadPlacement(placementKey As String) As KitPlacement Implements IKitHost.LoadPlacement
        Dim empty As New KitPlacement With {.IsEmpty = True}
        If String.IsNullOrWhiteSpace(placementKey) Then Return empty
        Dim node = TryCast(_store.PcPart.GetNode(PlacementPrefix & placementKey), JsonObject)
        If node Is Nothing Then Return empty
        Try
            Return New KitPlacement With {
                .IsEmpty = False,
                .Left = CInt(node("left").GetValue(Of Double)()),
                .Top = CInt(node("top").GetValue(Of Double)()),
                .Width = CInt(node("width").GetValue(Of Double)()),
                .Height = CInt(node("height").GetValue(Of Double)()),
                .Maximized = node("maximized").GetValue(Of Boolean)()
            }
        Catch
            Return empty
        End Try
    End Function

    Public Sub SavePlacement(placementKey As String, placement As KitPlacement) Implements IKitHost.SavePlacement
        If String.IsNullOrWhiteSpace(placementKey) OrElse placement Is Nothing OrElse placement.IsEmpty Then Return
        _store.PcPart.SetNode(PlacementPrefix & placementKey, New JsonObject From {
            {"left", placement.Left}, {"top", placement.Top}, {"width", placement.Width},
            {"height", placement.Height}, {"maximized", placement.Maximized}})
        SaveQuietly(_store.PcPart)
    End Sub

    Private Shared Sub SaveQuietly(file As SettingsStore.SettingsFile)
        Try
            file.Save()
        Catch
            ' A read-only settings folder keeps the state for this session only.
        End Try
    End Sub

    ' ---- search: caption, hint and every extra word (the old programs' words among them) ----

    Public Function SearchMatches(query As String, caption As String, hint As String,
                                  options As IEnumerable(Of String)) As Boolean Implements IKitHost.SearchMatches
        If String.IsNullOrWhiteSpace(query) Then Return True
        Dim q = query.Trim()
        Dim cmp = UiCulture.CompareInfo
        Dim hit = Function(text As String) Not String.IsNullOrEmpty(text) AndAlso cmp.IndexOf(text, q, CompareOptions.IgnoreCase) >= 0
        If hit(caption) OrElse hit(hint) Then Return True
        Return options IsNot Nothing AndAlso options.Any(Function(o) hit(o))
    End Function

    ' ---- timings ----

    Public Function TimingBegin() As Long Implements IKitHost.TimingBegin
        Return Stopwatch.GetTimestamp()
    End Function

    Public Sub TimingComplete(name As String, kind As KitTimingKind, startTicks As Long) Implements IKitHost.TimingComplete
        Dim elapsedMs = (Stopwatch.GetTimestamp() - startTicks) * 1000.0 / Stopwatch.Frequency
        TimingSink?.Invoke(name, kind, elapsedMs)
    End Sub

    ' ---- window chrome ----

    Public Sub ApplyTitleBar(hwnd As IntPtr) Implements IKitHost.ApplyTitleBar
        ThemePalette.ApplyTitleBar(hwnd, ThemePalette.ResolveIsDark())
    End Sub

    Public Sub EnableModelessKeyboard(window As Window) Implements IKitHost.EnableModelessKeyboard
        ' Pure WPF process: nothing to bridge.
    End Sub

    Public Sub PrepareDialog(dialogHwnd As IntPtr, ownerHwnd As IntPtr) Implements IKitHost.PrepareDialog
        ThemePalette.ApplyTitleBar(dialogHwnd, ThemePalette.ResolveIsDark())
    End Sub

    Public Function IdentityInk(name As String) As Color? Implements IKitHost.IdentityInk
        Return ThemePalette.IdentityInk(name, ThemePalette.ResolveIsDark(), IsHighContrast)
    End Function

    Public Sub NotifyThemeChanged()
        RaiseEvent ThemeChanged(Me, EventArgs.Empty)
    End Sub

    Public Sub NotifyLanguageChanged()
        RaiseEvent LanguageChanged(Me, EventArgs.Empty)
    End Sub

    Private Sub OnUserPreferenceChanged(sender As Object, e As UserPreferenceChangedEventArgs)
        Dim hcNow = SystemParameters.HighContrast
        If hcNow <> _lastHighContrast Then
            _lastHighContrast = hcNow
            RaiseEvent ThemeChanged(Me, EventArgs.Empty)
        ElseIf SharedPrefs.ThemeChoice() = "auto" Then
            RaiseEvent ThemeChanged(Me, EventArgs.Empty)
        End If
    End Sub

    Private Shared Function ReadTextScaleFactor() As Double
        Try
            Using k = Registry.CurrentUser.OpenSubKey("Software\Microsoft\Accessibility")
                Dim v = k?.GetValue("TextScaleFactor")
                If TypeOf v Is Integer Then
                    Dim pct = CInt(v)
                    If pct >= 100 AndAlso pct <= 225 Then Return pct / 100.0
                End If
            End Using
        Catch
        End Try
        Return 1.0
    End Function

    Private Shared Function ResolveUiFontFamily() As String
        For Each f In Fonts.SystemFontFamilies
            If String.Equals(f.Source, "Segoe UI Variable Text", StringComparison.OrdinalIgnoreCase) Then Return f.Source
        Next
        Return "Segoe UI"
    End Function

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        RemoveHandler SystemEvents.UserPreferenceChanged, AddressOf OnUserPreferenceChanged
    End Sub

End Class
