Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports Sza.UiKit.Host

' Panel colour schemes (FILEDO-0403). The window theme (Windows light or dark, ThemePalette) paints
' menus, dialogs and the Settings window; a panel scheme paints the file lists with their header, the
' F-key bar, the command line and the jobs strip - a surface deliberately outside the window theme
' (APP-STYLE section 5) with its own inks. Schemes are readable JSON files: the built-in ones in
' "schemes" beside the program, the user's own in "schemes" of the settings folder (a user file with a
' built-in's name replaces it). A malformed file is refused with a plain reason and never reaches the
' window. Built-in files already carry the lifted pairs (classic hues, every text pair at least 4.5:1,
' the exact originals kept under "lifted"); user schemes and "Follow Windows" are lifted on load. In
' Windows high contrast every scheme gives way to Windows' own colours (WINDOWS-UI 6.5).
Public NotInheritable Class PanelScheme

    Public Const FormatId As String = "filedo-commander-scheme/1"
    Public Const TextFloor As Double = 4.5
    Public Const GlyphFloor As Double = 3.0
    Public Const MaxFileBytes As Integer = 256 * 1024

    Public Shared ReadOnly RequiredRoles As String() = {
        "surface", "text", "folder", "hidden", "frame", "header.surface", "header.text",
        "cursor.bar", "cursor.text", "cursor.frame", "mark.text", "mark.cursor",
        "keybar.surface", "keybar.text", "cmdline.surface", "cmdline.text", "jobs.surface", "jobs.text"
    }
    ' "panel.active" and "panel.inactive" (FILEDO-0466): the frame that shows the active panel; a
    ' scheme without them keeps the window theme's accent and border.
    ' "title.*" and "tab.*" (FILEDO-1526): optional Total Commander / Far panel title and folder tab roles.
    Public Shared ReadOnly OptionalRoles As String() = {
        "alternate", "panel.active", "panel.inactive",
        "title.active.surface", "title.active.text", "title.inactive.surface", "title.inactive.text",
        "tab.active.surface", "tab.active.text", "tab.inactive.surface", "tab.inactive.text"
    }

    ' A user-created colour rule (FILEDO-1541) names its colour in a scheme by its own id, "user.<8 hex>"
    ' (ColourRuleList.NewId); the shipped rules keep their ids. A scheme of an older build names none of them.
    Public Const UserRulePrefix As String = "user."

    Public Shared Function IsUserRuleRole(role As String) As Boolean
        Return role IsNot Nothing AndAlso role.Length > UserRulePrefix.Length AndAlso role.StartsWith(UserRulePrefix, StringComparison.Ordinal)
    End Function

    ' The rule colours of this scheme: the shipped rules, then the user rules it names a colour for.
    Public Function RuleRoles() As List(Of String)
        Dim result As New List(Of String)(FileColorRules.RuleIds)
        result.AddRange(_colors.Keys.Where(AddressOf IsUserRuleRole).OrderBy(Function(r) r, StringComparer.Ordinal))
        Return result
    End Function

    Public Structure RoleContrast
        Public ReadOnly HasRatio As Boolean
        Public ReadOnly Ratio As Double
        Public ReadOnly Floor As Double

        Public Sub New(hasRatio As Boolean, ratio As Double, floor As Double)
            Me.HasRatio = hasRatio
            Me.Ratio = ratio
            Me.Floor = floor
        End Sub

        Public ReadOnly Property IsLow As Boolean
            Get
                Return HasRatio AndAlso Ratio + 0.0001 < Floor
            End Get
        End Property
    End Structure

    Public Property Id As String
    Public Property Name As String
    ' "builtin", "user" or "system" (high contrast).
    Public Property Origin As String
    Public Property SourcePath As String
    Public Property IsDark As Boolean
    Public Property FollowsWindows As Boolean
    ' True: the user explicitly saved exact colours (FILEDO-1526), so Effective skips auto-lifting.
    Public Property ExactColors As Boolean
    ' True: the cursor is a frame around the row (Total Commander); False: a solid bar.
    Public Property CursorFrame As Boolean
    Public Property FolderCapitals As Boolean
    Public Property FolderBrackets As Boolean
    Public Property PanelFont As String
    Public Property MonoFont As String

    Private ReadOnly _colors As New Dictionary(Of String, Color)(StringComparer.Ordinal)
    Private ReadOnly _brushes As New Dictionary(Of String, Brush)(StringComparer.Ordinal)

    ' FILEDO-0938: under a solid bar the lift can leave the marked ink equal to the plain cursor ink (yellow
    ' cannot be read on cyan, so both end up black). A marked name under such a cursor is then drawn as it is
    ' everywhere else, mark.text, on a plate of the list's surface inside the bar.
    Public Const MarkDistinctFloor As Double = 1.5

    Public ReadOnly Property NeedsMarkPlate As Boolean
        Get
            Return Not CursorFrame AndAlso ThemePalette.ContrastRatio(ColorOf("mark.cursor"), ColorOf("cursor.text")) < MarkDistinctFloor
        End Get
    End Property

    Public Function Has(role As String) As Boolean
        Return _colors.ContainsKey(role)
    End Function

    Public Function TryGet(role As String, ByRef c As Color) As Boolean
        Return _colors.TryGetValue(role, c)
    End Function

    Public Function ColorOf(role As String) As Color
        Dim c As Color
        If _colors.TryGetValue(role, c) Then Return c
        Return _colors("text")
    End Function

    Public Function Brush(role As String) As Brush
        Dim b As Brush = Nothing
        If _brushes.TryGetValue(role, b) Then Return b
        b = ThemePalette.FrozenBrush(ColorOf(role))
        _brushes(role) = b
        Return b
    End Function

    Public Function EffectiveRole(role As String, fallback As String) As String
        Return If(Has(role), role, fallback)
    End Function

    Public Function EffectiveBrush(role As String, fallback As String) As Brush
        Return Brush(EffectiveRole(role, fallback))
    End Function

    Public Function EffectiveColor(role As String, fallback As String) As Color
        Return ColorOf(EffectiveRole(role, fallback))
    End Function

    Friend Sub SetColor(role As String, c As Color)
        _colors(role) = c
        _brushes.Remove(role)
    End Sub

    Public ReadOnly Property Roles As IEnumerable(Of String)
        Get
            Return _colors.Keys
        End Get
    End Property

    ' The colours of the preview strip: surface, text, folder, cursor bar, marked, then the rule colours.
    Public Function PreviewColors() As List(Of Color)
        Dim result As New List(Of Color)()
        For Each role In {"surface", "text", "folder", "cursor.bar", "mark.text", "header.text"}.Concat(RuleRoles())
            Dim c As Color
            If _colors.TryGetValue(role, c) AndAlso Not result.Contains(c) Then result.Add(c)
        Next
        Return result
    End Function

    ' ---- reading -----------------------------------------------------------------------------------

    ' Reads one scheme file; Nothing with a plain reason when the file cannot be used.
    Public Shared Function Load(path As String, origin As String, ByRef problem As String) As PanelScheme
        problem = Nothing
        Try
            Dim info As New FileInfo(path)
            If info.Length > MaxFileBytes Then
                problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.tooLarge"), MaxFileBytes \ 1024)
                Return Nothing
            End If
            Dim scheme = Parse(File.ReadAllText(path), IO.Path.GetFileNameWithoutExtension(path).ToLowerInvariant(), origin, problem)
            If scheme IsNot Nothing Then scheme.SourcePath = path
            Return scheme
        Catch ex As Exception
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.cannotRead"), ex.Message)
            Return Nothing
        End Try
    End Function

    Public Shared Function Parse(json As String, id As String, origin As String, ByRef problem As String) As PanelScheme
        problem = Nothing
        Dim doc As JsonDocument
        Try
            doc = JsonDocument.Parse(json, New JsonDocumentOptions() With {.AllowTrailingCommas = True, .CommentHandling = JsonCommentHandling.Skip})
        Catch ex As JsonException
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.invalidJson"), If(ex.LineNumber, 0) + 1)
            Return Nothing
        End Try
        Using doc
            Dim root = doc.RootElement
            If root.ValueKind <> JsonValueKind.Object Then
                problem = CommanderText.T("tc.scheme.rootObject")
                Return Nothing
            End If
            If Text(root, "format") <> FormatId Then
                problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.badFormat"), FormatId)
                Return Nothing
            End If
            Dim scheme As New PanelScheme() With {.Id = id, .Origin = origin}
            scheme.Name = Text(root, "name")
            If String.IsNullOrWhiteSpace(scheme.Name) Then
                problem = CommanderText.T("tc.scheme.missingName")
                Return Nothing
            End If
            scheme.Name = scheme.Name.Trim()
            scheme.FollowsWindows = String.Equals(Text(root, "follow"), "windows", StringComparison.OrdinalIgnoreCase)
            scheme.IsDark = Flag(root, "dark")
            scheme.ExactColors = Flag(root, "exactColors")
            Dim cursor = If(Text(root, "cursor"), "bar")
            If cursor <> "bar" AndAlso cursor <> "frame" Then
                problem = CommanderText.T("tc.scheme.badCursor")
                Return Nothing
            End If
            scheme.CursorFrame = cursor = "frame"
            scheme.FolderCapitals = Flag(root, "folderCapitals")
            scheme.FolderBrackets = Flag(root, "folderBrackets")
            Dim font As JsonElement
            If root.TryGetProperty("font", font) AndAlso font.ValueKind = JsonValueKind.Object Then
                scheme.PanelFont = Text(font, "panel")
                scheme.MonoFont = Text(font, "commandLine")
            End If
            If scheme.FollowsWindows Then Return scheme

            Dim colors As JsonElement
            If Not root.TryGetProperty("colors", colors) OrElse colors.ValueKind <> JsonValueKind.Object Then
                problem = CommanderText.T("tc.scheme.missingColors")
                Return Nothing
            End If
            Dim known As New HashSet(Of String)(RequiredRoles.Concat(OptionalRoles).Concat(FileColorRules.RuleIds), StringComparer.Ordinal)
            For Each prop In colors.EnumerateObject()
                If FileColorRules.RetiredRuleIds.Contains(prop.Name) Then Continue For
                If Not known.Contains(prop.Name) AndAlso Not IsUserRuleRole(prop.Name) Then
                    problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.unknownRole"), prop.Name)
                    Return Nothing
                End If
                Dim c As Color
                If prop.Value.ValueKind <> JsonValueKind.String OrElse Not TryParseColor(prop.Value.GetString(), c) Then
                    problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.badColor"), prop.Name)
                    Return Nothing
                End If
                scheme._colors(prop.Name) = c
            Next
            For Each role In RequiredRoles
                If Not scheme._colors.ContainsKey(role) Then
                    problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.scheme.missingRole"), role)
                    Return Nothing
                End If
            Next
            Return scheme
        End Using
    End Function

    Private Shared Function Text(e As JsonElement, name As String) As String
        Dim v As JsonElement
        If e.TryGetProperty(name, v) AndAlso v.ValueKind = JsonValueKind.String Then Return v.GetString()
        Return Nothing
    End Function

    Private Shared Function Flag(e As JsonElement, name As String) As Boolean
        Dim v As JsonElement
        Return e.TryGetProperty(name, v) AndAlso v.ValueKind = JsonValueKind.True
    End Function

    ' "#RRGGBB", or "system:<name>" for a Windows system colour (SystemColors.<name>Color), read live.
    Public Shared Function TryParseColor(value As String, ByRef c As Color) As Boolean
        If String.IsNullOrWhiteSpace(value) Then Return False
        value = value.Trim()
        If value.StartsWith("system:", StringComparison.OrdinalIgnoreCase) Then
            Dim prop = GetType(SystemColors).GetProperty(value.Substring(7) & "Color", Reflection.BindingFlags.Public Or Reflection.BindingFlags.Static Or Reflection.BindingFlags.IgnoreCase)
            If prop Is Nothing OrElse prop.PropertyType IsNot GetType(Color) Then Return False
            c = DirectCast(prop.GetValue(Nothing), Color)
            Return True
        End If
        If value.Length <> 7 OrElse value(0) <> "#"c Then Return False
        Dim rgb As Integer
        If Not Integer.TryParse(value.Substring(1), Globalization.NumberStyles.HexNumber, Globalization.CultureInfo.InvariantCulture, rgb) Then Return False
        c = Color.FromRgb(CByte((rgb >> 16) And 255), CByte((rgb >> 8) And 255), CByte(rgb And 255))
        Return True
    End Function

    ' ---- derived schemes ---------------------------------------------------------------------------

    ' "Follow Windows": FileDO's own palette roles (dark or light by the window theme), so it follows every
    ' future FileDO palette change by itself.
    Public Function Resolve(palette As KitPalette, dark As Boolean) As PanelScheme
        If Not FollowsWindows Then Return Me
        Dim s = CopyHeader()
        s.IsDark = dark
        s.FollowsWindows = False
        Dim map = {
            ("surface", "SurfaceRaised"), ("text", "TextPrimary"), ("folder", "TextPrimary"), ("hidden", "TextMuted"),
            ("frame", "Border"), ("header.surface", "SurfaceSunken"), ("header.text", "TextMuted"),
            ("cursor.bar", "SurfaceSelected"), ("cursor.text", "TextPrimary"), ("cursor.frame", "Accent"),
            ("mark.text", "Accent"), ("mark.cursor", "Accent"), ("keybar.surface", "Control"), ("keybar.text", "TextPrimary"),
            ("cmdline.surface", "SurfaceSunken"), ("cmdline.text", "TextPrimary"),
            ("jobs.surface", "SurfaceRaised"), ("jobs.text", "TextPrimary")}
        For Each pair In map
            Dim c As Color
            If Not palette.TryGetColor(pair.Item2, c) Then palette.TryGetColor("TextPrimary", c)
            s._colors(pair.Item1) = c
        Next
        ' The list's own surface is drawn over the window: an unset (transparent) one takes the window's.
        Dim surface = s._colors("surface")
        If surface.A < 255 Then
            Dim window As Color
            If palette.TryGetColor("SurfaceWindow", window) Then s._colors("surface") = window
        End If
        Return s
    End Function

    ' Windows high contrast: every scheme gives way to the system colours; no kind or age colours.
    Public Shared Function HighContrast() As PanelScheme
        Dim s As New PanelScheme() With {.Id = "high-contrast", .Name = "High contrast", .Origin = "system", .CursorFrame = False}
        Dim map = {
            ("surface", SystemColors.WindowColor), ("text", SystemColors.WindowTextColor), ("folder", SystemColors.WindowTextColor),
            ("hidden", SystemColors.GrayTextColor), ("frame", SystemColors.WindowTextColor),
            ("header.surface", SystemColors.ControlColor), ("header.text", SystemColors.ControlTextColor),
            ("cursor.bar", SystemColors.HighlightColor), ("cursor.text", SystemColors.HighlightTextColor),
            ("cursor.frame", SystemColors.WindowTextColor), ("mark.text", SystemColors.HotTrackColor),
            ("mark.cursor", SystemColors.HighlightTextColor),
            ("keybar.surface", SystemColors.ControlColor), ("keybar.text", SystemColors.ControlTextColor),
            ("cmdline.surface", SystemColors.WindowColor), ("cmdline.text", SystemColors.WindowTextColor),
            ("jobs.surface", SystemColors.WindowColor), ("jobs.text", SystemColors.WindowTextColor)}
        For Each pair In map
            s._colors(pair.Item1) = pair.Item2
        Next
        s.IsDark = RelativeLightness(SystemColors.WindowColor) < 0.5
        Return s
    End Function

    Private Function CopyHeader() As PanelScheme
        Return New PanelScheme() With {
            .Id = Id, .Name = Name, .Origin = Origin, .SourcePath = SourcePath, .IsDark = IsDark,
            .FollowsWindows = FollowsWindows, .ExactColors = ExactColors, .CursorFrame = CursorFrame, .FolderCapitals = FolderCapitals,
            .FolderBrackets = FolderBrackets, .PanelFont = PanelFont, .MonoFont = MonoFont}
    End Function

    Private Shared Function RelativeLightness(c As Color) As Double
        Return (0.2126 * c.R + 0.7152 * c.G + 0.0722 * c.B) / 255.0
    End Function

    ' ---- contrast ------------------------------------------------------------------------------------

    ' Every pair the scheme draws text or a cue with: (ink role, background role, floor).
    Public Function Pairs() As List(Of (Ink As String, Back As String, Floor As Double))
        Dim result As New List(Of (Ink As String, Back As String, Floor As Double))()
        Dim backs As New List(Of String) From {"surface"}
        If Has("alternate") Then backs.Add("alternate")
        For Each back In backs
            For Each inkRole In {"text", "folder", "hidden", "mark.text"}.Concat(RuleRoles().Where(AddressOf Has))
                result.Add((inkRole, back, TextFloor))
            Next
        Next
        result.Add(("header.text", "header.surface", TextFloor))
        result.Add(("keybar.text", "keybar.surface", TextFloor))
        result.Add(("cmdline.text", "cmdline.surface", TextFloor))
        result.Add(("jobs.text", "jobs.surface", TextFloor))
        If CursorFrame Then
            ' The row is not filled inside the frame: the marked ink lies on the list's own backgrounds,
            ' never on cursor.bar (FILEDO-0925). The frame is a glyph-like cue.
            For Each back In backs
                result.Add(("mark.cursor", back, TextFloor))
            Next
        End If
        ' cursor.frame is also drawn dotted on the unfocused panel under bar-cursor schemes.
        result.Add(("cursor.frame", "surface", GlyphFloor))
        ' Under a frame cursor cursor.bar and cursor.text still paint the chrome.
        result.Add(("cursor.text", "cursor.bar", TextFloor))
        If Not CursorFrame Then result.Add(("mark.cursor", "cursor.bar", TextFloor))
        If Has("title.active.text") Then
            result.Add(("title.active.text", EffectiveRole("title.active.surface", "header.surface"), TextFloor))
        ElseIf Has("title.active.surface") Then
            result.Add(("header.text", "title.active.surface", TextFloor))
        End If
        If Has("title.inactive.text") Then
            result.Add(("title.inactive.text", EffectiveRole("title.inactive.surface", "header.surface"), TextFloor))
        ElseIf Has("title.inactive.surface") Then
            result.Add(("header.text", "title.inactive.surface", TextFloor))
        End If
        If Has("tab.active.text") Then
            result.Add(("tab.active.text", EffectiveRole("tab.active.surface", "cursor.bar"), TextFloor))
        ElseIf Has("tab.active.surface") Then
            result.Add(("cursor.text", "tab.active.surface", TextFloor))
        End If
        If Has("tab.inactive.text") Then
            result.Add(("tab.inactive.text", EffectiveRole("tab.inactive.surface", "keybar.surface"), TextFloor))
        ElseIf Has("tab.inactive.surface") Then
            result.Add(("keybar.text", "tab.inactive.surface", TextFloor))
        End If
        Return result
    End Function

    ' Worst contrast ratio for an ink role across every text surface it draws on (FILEDO-1526).
    Public Function ContrastOf(role As String) As RoleContrast
        If String.IsNullOrEmpty(role) OrElse Not Has(role) Then Return New RoleContrast(False, 0, TextFloor)
        Dim matches = Pairs().Where(Function(p) p.Ink = role AndAlso p.Floor >= TextFloor).ToList()
        If matches.Count = 0 Then Return New RoleContrast(False, 0, TextFloor)
        Dim worst = Double.MaxValue
        Dim floor = TextFloor
        For Each p In matches
            Dim r = ThemePalette.ContrastRatio(ColorOf(p.Ink), ColorOf(p.Back))
            If r < worst Then worst = r
            If p.Floor > floor Then floor = p.Floor
        Next
        Return New RoleContrast(True, worst, floor)
    End Function

    ' The pairs below their floor, as "ink on back 3.21:1 < 4.5".
    Public Function FailingPairs() As List(Of String)
        Dim failing As New List(Of String)()
        For Each p In Pairs()
            Dim ratio = ThemePalette.ContrastRatio(ColorOf(p.Ink), ColorOf(p.Back))
            If ratio + 0.0001 < p.Floor Then
                failing.Add(String.Format(Globalization.CultureInfo.InvariantCulture, "{0} on {1} {2:0.00}:1 < {3}", p.Ink, p.Back, ratio, p.Floor))
            End If
        Next
        Return failing
    End Function

    ' A copy whose inks below the floor are moved, in small steps, toward white or black (whichever
    ' reaches the floor against the background), so the hue stays and only the lightness changes.
    Public Function Lifted() As PanelScheme
        Dim s = CopyHeader()
        For Each pair In _colors
            s._colors(pair.Key) = pair.Value
        Next
        ' Each ink is lifted once against every background it lies on: a later pair never undoes an
        ' earlier one (FILEDO-0925). No role is both an ink and a background.
        For Each inkPairs In Pairs().GroupBy(Function(p) p.Ink)
            Dim backs = inkPairs.Select(Function(p) s.ColorOf(p.Back)).ToList()
            s._colors(inkPairs.Key) = LiftInk(s.ColorOf(inkPairs.Key), backs, inkPairs.Max(Function(p) p.Floor))
        Next
        Return s
    End Function

    Public Shared Function LiftInk(ink As Color, back As Color, floor As Double) As Color
        Return LiftInk(ink, New Color() {back}, floor)
    End Function

    ' The ink reaches the floor on every one of the backgrounds; where no shade on the way to white or
    ' black does, the shade whose worst ratio is the highest.
    Public Shared Function LiftInk(ink As Color, backs As IReadOnlyList(Of Color), floor As Double) As Color
        Dim worst As Func(Of Color, Double) = Function(c) backs.Min(Function(b) ThemePalette.ContrastRatio(c, b))
        If worst(ink) >= floor Then Return ink
        Dim best = ink
        For Each target In {Color.FromRgb(255, 255, 255), Color.FromRgb(0, 0, 0)}.OrderByDescending(worst)
            For stepIndex = 1 To 20
                Dim c = KitPalette.Blend(target, ink, stepIndex / 20.0)
                If worst(c) >= floor Then Return c
                If worst(c) > worst(best) Then best = c
            Next
        Next
        Return best
    End Function

End Class

' The schemes on offer: the built-in files beside the program, then the user's own files.
Public NotInheritable Class SchemeLibrary

    Public Const SchemeSetting As String = "look.scheme"
    Public Const PanelFontSetting As String = "look.panelFont"
    Public Const MonoFontSetting As String = "look.commandLineFont"
    Public Const DefaultSchemeId As String = "follow-windows"

    ' The order of the built-in schemes in every list.
    Public Shared ReadOnly BuiltinOrder As String() = {
        "norton-commander", "volkov-commander", "dos-navigator-light", "dos-navigator-dark", "explorer", "explorer-dark",
        "total-commander-light", "total-commander-dark", "far-manager", "follow-windows"
    }

    Public ReadOnly Property Schemes As New List(Of PanelScheme)()
    ' "file name: reason" for every file that was refused.
    Public ReadOnly Property Refused As New List(Of String)()

    Public Shared ReadOnly Property BuiltinFolder As String
        Get
            ' Beside the program; a single-file exe has no assembly location, a loaded assembly has one.
            Dim location = GetType(SchemeLibrary).Assembly.Location
            Dim dir = If(String.IsNullOrEmpty(location), AppContext.BaseDirectory, Path.GetDirectoryName(location))
            Return Path.Combine(dir, "schemes")
        End Get
    End Property

    Public Shared Function UserFolder(store As SettingsStore) As String
        Return Path.Combine(store.Folder, "schemes")
    End Function

    Public Shared Function Load(builtinFolder As String, userFolder As String) As SchemeLibrary
        Dim found As New SchemeLibrary()
        Dim builtins = found.ReadFolder(builtinFolder, "builtin")
        Dim users = found.ReadFolder(userFolder, "user")
        For Each id In BuiltinOrder
            Dim user = users.FirstOrDefault(Function(s) s.Id = id)
            Dim own = builtins.FirstOrDefault(Function(s) s.Id = id)
            If user IsNot Nothing Then
                found.Schemes.Add(user)
            ElseIf own IsNot Nothing Then
                found.Schemes.Add(own)
            End If
        Next
        For Each s In builtins.Where(Function(b) Not BuiltinOrder.Contains(b.Id))
            If Not users.Any(Function(u) u.Id = s.Id) Then found.Schemes.Add(s)
        Next
        For Each s In users.Where(Function(u) Not found.Schemes.Contains(u)).OrderBy(Function(u) u.Name, StringComparer.CurrentCultureIgnoreCase)
            found.Schemes.Add(s)
        Next
        Return found
    End Function

    Private Function ReadFolder(folder As String, origin As String) As List(Of PanelScheme)
        Dim result As New List(Of PanelScheme)()
        If String.IsNullOrEmpty(folder) OrElse Not Directory.Exists(folder) Then Return result
        Dim files As String()
        Try
            files = Directory.GetFiles(folder, "*.json")
        Catch
            Return result
        End Try
        Array.Sort(files, StringComparer.OrdinalIgnoreCase)
        For Each f In files
            Dim problem As String = Nothing
            Dim s = PanelScheme.Load(f, origin, problem)
            If s Is Nothing Then
                Refused.Add(Path.GetFileName(f) & ": " & problem)
            Else
                result.Add(s)
            End If
        Next
        Return result
    End Function

    Public Function Find(id As String) As PanelScheme
        If String.IsNullOrEmpty(id) Then Return Nothing
        Return Schemes.FirstOrDefault(Function(s) String.Equals(s.Id, id, StringComparison.OrdinalIgnoreCase))
    End Function

    ' What the panels draw with: Windows' colours in high contrast; "Follow Windows" resolved against
    ' the window theme; user schemes lifted to the contrast floor; built-in files as they are.
    Public Shared Function Effective(chosen As PanelScheme, isDark As Boolean, highContrast As Boolean) As PanelScheme
        If highContrast Then Return PanelScheme.HighContrast()
        If chosen Is Nothing Then Return Nothing
        If chosen.FollowsWindows Then Return chosen.Resolve(ThemePalette.Build(isDark, False), isDark).Lifted()
        If chosen.Origin = "user" AndAlso Not chosen.ExactColors Then Return chosen.Lifted()
        Return chosen
    End Function

End Class
