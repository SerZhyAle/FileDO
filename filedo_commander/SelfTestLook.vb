Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' The self-test rows of FILEDO-0403 (run from SelfTest.Run): every built-in scheme file parses and
' meets the contrast floor on every text pair; malformed user schemes are refused with a reason and a
' good user copy replaces its built-in; user schemes are lifted to the floor; Windows high contrast
' replaces every scheme; the age and kind rules classify a synthetic file set; the font filter; and a
' window applies a chosen scheme at once. No window is shown, no registry value is written.
Friend Module SelfTestLook

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Public Sub Run(scratch As String)
        CheckBuiltins()
        CheckMarkedCursorCue()
        ' The refusal texts are compared in English, whatever language this Windows speaks.
        Dim spoken = SharedPrefs.LanguageOverride
        SharedPrefs.LanguageOverride = "en"
        Try
            CheckUserSchemes(scratch)
        Finally
            SharedPrefs.LanguageOverride = spoken
        End Try
        CheckHighContrast()
        CheckDefaultButtonSize()
        CheckRules()
        RunColourRules(scratch)
        CheckMediaTables()
        CheckFonts()
        CheckWindowLook(scratch)
        CheckClassicPanelHierarchy(scratch)
        RunSchemeFeatures(scratch)
    End Sub

    ' FILEDO-1625: all 5 classic schemes provide distinct active/inactive title bars and panel frames,
    ' pass all pair contrast floors, and keep cursor.frame >= GlyphFloor on surface.
    Private Sub CheckClassicPanelHierarchy(scratch As String)
        Dim classic = {"total-commander-light", "total-commander-dark", "dos-navigator-light", "dos-navigator-dark", "norton-commander"}
        Dim schemesLib = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing)
        Dim store As New SettingsStore(Path.Combine(scratch, "classic-hierarchy"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            Dim issues As New List(Of String)()
            For Each id In classic
                Dim raw = schemesLib.Find(id)
                If raw Is Nothing Then
                    issues.Add(id & ":missing")
                    Continue For
                End If
                If raw.FailingPairs().Count > 0 Then issues.Add(id & ":pairs:" & String.Join(";", raw.FailingPairs()))
                If raw.ColorOf("title.active.surface") = raw.ColorOf("title.inactive.surface") Then issues.Add(id & ":same-title-bg")
                If raw.ColorOf("panel.active") = raw.ColorOf("panel.inactive") Then issues.Add(id & ":same-panel-frame")
                If ThemePalette.ContrastRatio(raw.ColorOf("cursor.frame"), raw.ColorOf("surface")) + 0.0001 < PanelScheme.GlyphFloor Then
                    issues.Add(id & ":low-cursor-frame")
                End If
                w.ChooseScheme(id)
                If Not SystemParameters.HighContrast Then
                    w.SetActive(False)
                    Dim leftBg = TryCast(DirectCast(w.LeftHost.LabPathRow, Grid).Background, SolidColorBrush)?.Color
                    Dim rightBg = TryCast(DirectCast(w.RightHost.LabPathRow, Grid).Background, SolidColorBrush)?.Color
                    Dim leftBorder = TryCast(w.LeftHost.BorderBrush, SolidColorBrush)?.Color
                    Dim rightBorder = TryCast(w.RightHost.BorderBrush, SolidColorBrush)?.Color
                    If leftBg.Equals(rightBg) OrElse leftBorder.Equals(rightBorder) Then issues.Add(id & ":left-active-indistinct")
                    w.SetActive(True)
                    Dim leftBg2 = TryCast(DirectCast(w.LeftHost.LabPathRow, Grid).Background, SolidColorBrush)?.Color
                    Dim rightBg2 = TryCast(DirectCast(w.RightHost.LabPathRow, Grid).Background, SolidColorBrush)?.Color
                    Dim leftBorder2 = TryCast(w.LeftHost.BorderBrush, SolidColorBrush)?.Color
                    Dim rightBorder2 = TryCast(w.RightHost.BorderBrush, SolidColorBrush)?.Color
                    If leftBg2.Equals(rightBg2) OrElse leftBorder2.Equals(rightBorder2) OrElse leftBg2.Equals(leftBg) Then
                        issues.Add(id & ":right-active-indistinct")
                    End If
                End If
            Next
            Check("look:classic-panel-hierarchy", issues.Count = 0, String.Join(", ", issues))
        Finally
            w.Close()
        End Try
    End Sub

    ' FILEDO-1526: targeted checks for contrast warnings (exact DOS colours), export/import round-trip,
    ' Far Manager colour file reader (.farconfig / .reg), malformed file refusal, and TC tab/title colours.
    Friend Sub RunSchemeFeatures(scratch As String)
        Dim spoken = SharedPrefs.LanguageOverride
        SharedPrefs.LanguageOverride = "en"
        Try
            CheckContrastWarningExactDos(scratch)
            CheckExportImportRoundtrip(scratch)
            CheckFarConfigImport(scratch)
            CheckFarRegImport(scratch)
            CheckMalformedFarAndSchemeRefused(scratch)
            CheckTcTabAndTitleColours(scratch)
        Finally
            SharedPrefs.LanguageOverride = spoken
        End Try
    End Sub

    Private Sub CheckContrastWarningExactDos(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "scheme-contrast"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            w.ChooseScheme("norton-commander")
            Dim copyId = w.SaveAsMyScheme()
            Dim yellow = Color.FromRgb(&HFF, &HFF, &H55)
            Dim cyan = Color.FromRgb(&H0, &HAA, &HAA)
            Dim okBar = w.EditColor("cursor.bar", cyan)
            Dim okMark = w.EditColor("mark.cursor", yellow)
            Dim shown = w.ChosenShown
            Dim contrast = SettingsPageColours.ContrastOf(shown, "mark.cursor")
            Dim textContrast = SettingsPageColours.ContrastOf(shown, "text")
            Dim savedExact = shown IsNot Nothing AndAlso shown.ExactColors AndAlso
                             shown.ColorOf("mark.cursor") = yellow AndAlso shown.ColorOf("cursor.bar") = cyan AndAlso
                             (SystemParameters.HighContrast OrElse w.Look.ColorOf("mark.cursor") = yellow)

            ' Build the actual Colours page row control for mark.cursor and text.
            Dim ctx As New SettingsContext With {.Host = CommanderSettings.KitHost(store), .Window = Function() w}
            Dim page = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry("colours").Build(ctx)), Sza.UiKit.Model.SettingsPage)
            Dim allRows = CommanderSettings.AllRows(page).ToList()
            Dim markRow = allRows.OfType(Of Sza.UiKit.Model.CustomValueSetting(Of String))().FirstOrDefault(Function(r) r.Id = "colour-mark-cursor")
            Dim textRow = allRows.OfType(Of Sza.UiKit.Model.CustomValueSetting(Of String))().FirstOrDefault(Function(r) r.Id = "colour-text")
            Dim markBox = If(markRow IsNot Nothing, TryCast(markRow.Create(New StubSlot(Of String)(SettingsPageColours.ColourOf(shown, "mark.cursor"))), ColorBox), Nothing)
            Dim textBox = If(textRow IsNot Nothing, TryCast(textRow.Create(New StubSlot(Of String)(SettingsPageColours.ColourOf(shown, "text"))), ColorBox), Nothing)
            Dim warnShown = markBox IsNot Nothing AndAlso markBox.HasLowContrastWarning AndAlso markBox.ContrastLabel.Text.Contains(String.Format("{0:0.0}:1", 4.5))
            Dim textClean = textBox IsNot Nothing AndAlso Not textBox.HasLowContrastWarning AndAlso textBox.ContrastLabel.Visibility = Visibility.Visible

            Check("look:contrast-warning-yellow-on-cyan",
                  copyId = "my-norton-commander" AndAlso okBar AndAlso okMark AndAlso savedExact AndAlso
                  contrast.HasRatio AndAlso contrast.IsLow AndAlso contrast.Ratio < 4.5 AndAlso
                  Not textContrast.IsLow AndAlso warnShown AndAlso textClean,
                  $"exact={savedExact} ratio={contrast.Ratio:0.00} warn={warnShown} label='{markBox?.ContrastLabel?.Text}' textClean={textClean}")
        Finally
            w.Close()
        End Try
    End Sub

    Private NotInheritable Class StubSlot(Of T)
        Implements Sza.UiKit.Model.IValueSlot(Of T)
        Private _value As T
        Public Event Changed As EventHandler Implements Sza.UiKit.Model.IValueSlot(Of T).Changed
        Public ReadOnly Property Value As T Implements Sza.UiKit.Model.IValueSlot(Of T).Value
            Get
                Return _value
            End Get
        End Property
        Public ReadOnly Property IsEnabled As Boolean Implements Sza.UiKit.Model.IValueSlot(Of T).IsEnabled
            Get
                Return True
            End Get
        End Property
        Public ReadOnly Property Session As Sza.UiKit.Model.IPageSession Implements Sza.UiKit.Model.IValueSlot(Of T).Session
            Get
                Return Nothing
            End Get
        End Property
        Public Sub New(initial As T)
            _value = initial
        End Sub
        Public Sub Commit(newValue As T) Implements Sza.UiKit.Model.IValueSlot(Of T).Commit
            _value = newValue
            RaiseEvent Changed(Me, EventArgs.Empty)
        End Sub
    End Class

    Private Sub CheckExportImportRoundtrip(scratch As String)
        Dim srcStore As New SettingsStore(Path.Combine(scratch, "scheme-export-src"), "SELFTEST-PC")
        Dim srcDir = SchemeLibrary.UserFolder(srcStore)
        Dim problem As String = Nothing

        ' 1) Built-in scheme round-trip.
        Dim builtin = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing).Find("norton-commander")
        Dim builtinPath = Path.Combine(scratch, "norton-exported.json")
        Dim expBuiltin = SchemeEditor.ExportScheme(builtin, True, builtinPath, problem)
        Dim dstStore1 As New SettingsStore(Path.Combine(scratch, "scheme-import-dst1"), "SELFTEST-PC")
        Dim impBuiltinId = If(expBuiltin, SchemeEditor.ImportScheme(builtinPath, SchemeLibrary.UserFolder(dstStore1), problem), Nothing)
        Dim dstLib1 = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(dstStore1))
        Dim impBuiltin = If(impBuiltinId IsNot Nothing, SchemeLibrary.Effective(dstLib1.Find(impBuiltinId), True, False), Nothing)
        Dim builtinMatch = impBuiltin IsNot Nothing AndAlso builtin.Roles.All(Function(r) impBuiltin.Has(r) AndAlso impBuiltin.ColorOf(r) = builtin.ColorOf(r))

        ' 2) Edited user scheme with exact DOS yellow-on-cyan and tab/title colours.
        Dim copyId = SchemeEditor.SaveAs(srcDir, builtin, "norton-commander", "My Exact DOS", problem)
        Dim srcLib = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, srcDir)
        Dim copyScheme = srcLib.Find(copyId)
        SchemeEditor.SetColor(copyScheme, "cursor.bar", Color.FromRgb(&H0, &HAA, &HAA), problem)
        SchemeEditor.SetColor(copyScheme, "mark.cursor", Color.FromRgb(&HFF, &HFF, &H55), problem)
        SchemeEditor.SetColor(copyScheme, "title.active.surface", Color.FromRgb(&H11, &H22, &H55), problem)
        SchemeEditor.SetColor(copyScheme, "title.active.text", Color.FromRgb(&HFF, &HFF, &HFF), problem)
        SchemeEditor.SetColor(copyScheme, "tab.active.surface", Color.FromRgb(&H22, &H44, &H88), problem)
        SchemeEditor.SetColor(copyScheme, "tab.active.text", Color.FromRgb(&HEE, &HEE, &HAA), problem)
        srcLib = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, srcDir)
        Dim srcEff = SchemeLibrary.Effective(srcLib.Find(copyId), True, False)
        Dim userPath = Path.Combine(scratch, "exact-dos.json")
        Dim expUser = SchemeEditor.ExportScheme(srcEff, True, userPath, problem)
        Dim dstStore2 As New SettingsStore(Path.Combine(scratch, "scheme-import-dst2"), "SELFTEST-PC")
        Dim impUserId = If(expUser, SchemeEditor.ImportScheme(userPath, SchemeLibrary.UserFolder(dstStore2), problem), Nothing)
        Dim dstLib2 = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(dstStore2))
        Dim impUser = If(impUserId IsNot Nothing, SchemeLibrary.Effective(dstLib2.Find(impUserId), True, False), Nothing)
        Dim userMatch = impUser IsNot Nothing AndAlso impUser.ExactColors AndAlso
                        srcEff.Roles.All(Function(r) impUser.Has(r) AndAlso impUser.ColorOf(r) = srcEff.ColorOf(r)) AndAlso
                        impUser.ColorOf("mark.cursor") = Color.FromRgb(&HFF, &HFF, &H55)

        Check("look:export-import-roundtrip", expBuiltin AndAlso builtinMatch AndAlso expUser AndAlso userMatch,
              $"builtin={builtinMatch} user={userMatch} problem={problem}")
    End Sub

    Private Sub CheckFarConfigImport(scratch As String)
        Dim farFile = Path.Combine(scratch, "far-sample.farconfig")
        Dim xml = "<?xml version=""1.0"" encoding=""UTF-8""?>" & vbLf &
                  "<farconfig>" & vbLf &
                  "  <colors>" & vbLf &
                  "    <object name=""Panel.Text"" background=""00000001"" foreground=""0000000B"" flags=""fg4bit bg4bit"" />" & vbLf &
                  "    <object name=""Panel.SelectedText"" foreground=""0000000E"" flags=""fg4bit"" />" & vbLf &
                  "    <object name=""Panel.Cursor"" background=""FFA08000"" foreground=""FF000000"" flags="""" />" & vbLf &
                  "    <object name=""Panel.ColumnTitle"" background=""00000001"" foreground=""0000000E"" flags=""fg4bit bg4bit"" />" & vbLf &
                  "    <object name=""Panel.SelectedTitle"" background=""00000003"" foreground=""00000000"" flags=""fg4bit bg4bit"" />" & vbLf &
                  "    <object name=""KeyBar.Text"" background=""00000003"" foreground=""00000000"" flags=""fg4bit bg4bit"" />" & vbLf &
                  "    <object name=""CommandLine"" background=""00000000"" foreground=""00000007"" flags=""fg4bit bg4bit"" />" & vbLf &
                  "  </colors>" & vbLf &
                  "</farconfig>" & vbLf
        File.WriteAllText(farFile, xml, System.Text.Encoding.UTF8)
        Dim userDir = Path.Combine(scratch, "farconfig-user")
        Dim problem As String = Nothing
        Dim id = SchemeEditor.ReadFarFile(farFile, userDir, "Far colours", problem)
        Dim loaded = If(id IsNot Nothing, SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, userDir).Find(id), Nothing)
        Dim ok = loaded IsNot Nothing AndAlso
                 loaded.ColorOf("surface") = Color.FromRgb(&H0, &H0, &H80) AndAlso
                 loaded.ColorOf("text") = Color.FromRgb(&H0, &HFF, &HFF) AndAlso
                 loaded.ColorOf("mark.text") = Color.FromRgb(&HFF, &HFF, &H0) AndAlso
                 loaded.ColorOf("cursor.bar") = Color.FromRgb(&H0, &H80, &HA0) AndAlso
                 loaded.ColorOf("cursor.text") = Color.FromRgb(&H0, &H0, &H0) AndAlso
                 loaded.ColorOf("header.text") = Color.FromRgb(&HFF, &HFF, &H0) AndAlso
                 loaded.ColorOf("title.active.surface") = Color.FromRgb(&H0, &H80, &H80) AndAlso
                 loaded.ColorOf("cmdline.surface") = Color.FromRgb(&H0, &H0, &H0)
        Check("look:far-import-farconfig", ok, $"id={id} problem={problem}")
    End Sub

    Private Sub CheckFarRegImport(scratch As String)
        Dim userDir = Path.Combine(scratch, "farreg-user")
        Dim problem As String = Nothing

        ' 1) Far 1.x/2.x CurrentPalette hex blob (UTF-16 LE BOM, regedit 5.00).
        Dim bytes(105) As Byte
        bytes(15) = &H1B ' Panel.Text: cyan on blue
        bytes(16) = &H1E ' Panel.SelectedText: yellow on blue
        bytes(17) = &H1F ' Panel.HighlightText: white on blue
        bytes(19) = &H30 ' Panel.Cursor: black on cyan
        bytes(21) = &H1B ' Panel.Title: cyan on blue
        bytes(22) = &H30 ' Panel.SelectedTitle: black on cyan
        bytes(23) = &H1E ' Panel.ColumnTitle: yellow on blue
        bytes(67) = &H1B ' Panel.Box: cyan
        bytes(100) = &H30 ' KeyBar.Text: black on cyan
        bytes(102) = &H7 ' CommandLine: grey on black
        Dim hexParts = bytes.Select(Function(b) b.ToString("x2", Globalization.CultureInfo.InvariantCulture)).ToArray()
        Dim line1 = String.Join(",", hexParts.Take(40))
        Dim line2 = String.Join(",", hexParts.Skip(40))
        Dim reg5 = "Windows Registry Editor Version 5.00" & vbCrLf & vbCrLf &
                   "[HKEY_CURRENT_USER\Software\Far2\Colors]" & vbCrLf &
                   """CurrentPalette""=hex:" & line1 & ",\" & vbCrLf &
                   "  " & line2 & vbCrLf
        Dim reg5Path = Path.Combine(scratch, "far-palette.reg")
        File.WriteAllText(reg5Path, reg5, New System.Text.UnicodeEncoding(False, True))
        Dim id5 = SchemeEditor.ReadFarFile(reg5Path, userDir, "Far", problem)
        Dim s5 = If(id5 IsNot Nothing, SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, userDir).Find(id5), Nothing)
        Dim ok5 = s5 IsNot Nothing AndAlso
                  s5.ColorOf("surface") = Color.FromRgb(&H0, &H0, &H80) AndAlso
                  s5.ColorOf("text") = Color.FromRgb(&H0, &HFF, &HFF) AndAlso
                  s5.ColorOf("cursor.bar") = Color.FromRgb(&H0, &H80, &H80) AndAlso
                  s5.ColorOf("title.active.surface") = Color.FromRgb(&H0, &H80, &H80)

        ' 2) REGEDIT4 named dword entries.
        Dim reg4 = "REGEDIT4" & vbCrLf & vbCrLf &
                   "[HKEY_CURRENT_USER\Software\Far\Colors]" & vbCrLf &
                   """Col_PanelText""=dword:0000001f" & vbCrLf &
                   """Col_PanelCursor""=dword:00000020" & vbCrLf
        Dim reg4Path = Path.Combine(scratch, "far-named.reg")
        File.WriteAllText(reg4Path, reg4, System.Text.Encoding.ASCII)
        Dim id4 = SchemeEditor.ReadFarFile(reg4Path, userDir, "Far", problem)
        Dim s4 = If(id4 IsNot Nothing, SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, userDir).Find(id4), Nothing)
        Dim ok4 = s4 IsNot Nothing AndAlso
                  s4.ColorOf("surface") = Color.FromRgb(&H0, &H0, &H80) AndAlso
                  s4.ColorOf("text") = Color.FromRgb(&HFF, &HFF, &HFF) AndAlso
                  s4.ColorOf("cursor.bar") = Color.FromRgb(&H0, &H80, &H0)

        Check("look:far-import-reg", ok5 AndAlso ok4, $"ok5={ok5} ok4={ok4} id5={id5} id4={id4} problem={problem}")
    End Sub

    Private Sub CheckMalformedFarAndSchemeRefused(scratch As String)
        Dim userDir = Path.Combine(scratch, "refuse-user")
        Directory.CreateDirectory(userDir)
        Dim existingPath = Path.Combine(userDir, "keep-me.json")
        Dim existingBytes = File.ReadAllBytes(Path.Combine(SchemeLibrary.BuiltinFolder, "norton-commander.json"))
        File.WriteAllBytes(existingPath, existingBytes)

        Dim badCases As New List(Of (Name As String, Content As Byte(), IsFar As Boolean)) From {
            ("bad-scheme.json", System.Text.Encoding.UTF8.GetBytes("{ ""format"": "), False),
            ("no-format.json", System.Text.Encoding.UTF8.GetBytes("{ ""name"": ""X"", ""colors"": {} }"), False),
            ("broken.farconfig", System.Text.Encoding.UTF8.GetBytes("<farconfig><colors><object"), True),
            ("empty.farconfig", System.Text.Encoding.UTF8.GetBytes("<farconfig><other/></farconfig>"), True),
            ("bad-header.reg", System.Text.Encoding.UTF8.GetBytes("[HKEY_CURRENT_USER\Software\Far\Colors]" & vbCrLf), True),
            ("bad-hex.reg", System.Text.Encoding.UTF8.GetBytes("REGEDIT4" & vbCrLf & "[HKEY_CURRENT_USER\Software\Far\Colors]" & vbCrLf & """CurrentPalette""=hex:ZZ,1B" & vbCrLf), True),
            ("binary.farconfig", New Byte() {0, 1, 2, 3, 255}, True)
        }
        Dim failures As New List(Of String)()
        For Each item In badCases
            Dim p = Path.Combine(scratch, item.Name)
            File.WriteAllBytes(p, item.Content)
            Dim problem As String = Nothing
            Dim id = If(item.IsFar,
                        SchemeEditor.ReadFarFile(p, userDir, "Far", problem),
                        SchemeEditor.ImportScheme(p, userDir, problem))
            If id IsNot Nothing OrElse String.IsNullOrWhiteSpace(problem) Then
                failures.Add(item.Name & " (id=" & If(id, "null") & ", problem='" & If(problem, "") & "')")
            End If
        Next
        Dim filesAfter = Directory.GetFiles(userDir)
        Dim untouched = filesAfter.Length = 1 AndAlso
                        Path.GetFileName(filesAfter(0)) = "keep-me.json" AndAlso
                        File.ReadAllBytes(filesAfter(0)).SequenceEqual(existingBytes)
        Check("look:malformed-far-and-scheme-refused", failures.Count = 0 AndAlso untouched,
              $"failures=[{String.Join("; ", failures)}] untouched={untouched}")
    End Sub

    Private Sub CheckTcTabAndTitleColours(scratch As String)
        Dim tcFile = Path.Combine(scratch, "tc-tab-title.ini")
        ' COLORREF: R + G*256 + B*65536
        Dim activeTitle = &H22 + &H33 * 256 + &H66 * 65536      ' #223366
        Dim activeTitleText = &HFF + &HFF * 256 + &HCC * 65536  ' #FFFFCC
        Dim inactiveTitle = &H44 + &H44 * 256 + &H44 * 65536    ' #444444
        Dim inactiveTitleText = &HCC + &HCC * 256 + &HCC * 65536 ' #CCCCCC
        Dim activeTab = &H11 + &H55 * 256 + &H77 * 65536        ' #115577
        Dim iniText = "[Colors]" & vbCrLf &
                      "BackColor=0" & vbCrLf &
                      "ForeColor=16777215" & vbCrLf &
                      $"ActiveTitle={activeTitle}" & vbCrLf &
                      $"ActiveTitleText={activeTitleText}" & vbCrLf &
                      $"InactiveTitle={inactiveTitle}" & vbCrLf &
                      $"InactiveTitleText={inactiveTitleText}" & vbCrLf &
                      $"ActiveTabColor={activeTab}" & vbCrLf
        File.WriteAllText(tcFile, iniText)

        Dim store As New SettingsStore(Path.Combine(scratch, "tc-tab-title-store"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            w.LeftHost.State.NewTab(scratch)
            w.LeftHost.View.Folder = scratch
            w.RightHost.View.Folder = scratch
            Dim read = w.ReadTcColours(tcFile)
            Dim s = w.ChosenScheme
            Dim rolesOk = s IsNot Nothing AndAlso
                          s.ColorOf("title.active.surface") = Color.FromRgb(&H22, &H33, &H66) AndAlso
                          s.ColorOf("title.active.text") = Color.FromRgb(&HFF, &HFF, &HCC) AndAlso
                          s.ColorOf("title.inactive.surface") = Color.FromRgb(&H44, &H44, &H44) AndAlso
                          s.ColorOf("title.inactive.text") = Color.FromRgb(&HCC, &HCC, &HCC) AndAlso
                          s.ColorOf("tab.active.surface") = Color.FromRgb(&H11, &H55, &H77) AndAlso
                          s.Has("tab.active.text")

            w.LeftHost.IsActivePanel = True
            w.RightHost.IsActivePanel = False
            w.ApplyLook()
            Dim appliedOk = True
            If Not SystemParameters.HighContrast Then
                Dim eff = w.Look
                Dim leftPathBg = TryCast(DirectCast(w.LeftHost.LabPathRow, Grid).Background, SolidColorBrush)?.Color
                Dim rightPathBg = TryCast(DirectCast(w.RightHost.LabPathRow, Grid).Background, SolidColorBrush)?.Color
                Dim leftCrumb = w.LeftHost.PathCrumbs.Children.OfType(Of Button)().FirstOrDefault()
                Dim leftCrumbFg = TryCast(leftCrumb?.Foreground, SolidColorBrush)?.Color
                Dim activeTabBtn = w.LeftHost.TabStrip.Children.OfType(Of PanelTabButton)().FirstOrDefault(Function(b) b.IsActiveTab)
                Dim activeTabBg = TryCast(activeTabBtn?.Background, SolidColorBrush)?.Color
                appliedOk = leftPathBg.Equals(eff.ColorOf("title.active.surface")) AndAlso
                            rightPathBg.Equals(eff.ColorOf("title.inactive.surface")) AndAlso
                            leftCrumbFg.Equals(eff.ColorOf("title.active.text")) AndAlso
                            activeTabBg.Equals(eff.ColorOf("tab.active.surface"))
            End If
            Dim settingsOk = {"title.active.surface", "title.active.text", "title.inactive.surface", "title.inactive.text",
                              "tab.active.surface", "tab.active.text", "tab.inactive.surface", "tab.inactive.text"}.
                              All(Function(r) SettingsPageColours.Roles.Contains(r, StringComparer.Ordinal))
            Check("look:tc-tab-title-colours", read AndAlso rolesOk AndAlso appliedOk AndAlso settingsOk,
                  $"read={read} roles={rolesOk} applied={appliedOk} settings={settingsOk}")
        Finally
            w.Close()
        End Try
    End Sub

    Private Sub CheckBuiltins()
        Dim found = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing)
        Check("look:builtin-files-parse", found.Refused.Count = 0, String.Join("; ", found.Refused))
        Dim missing = SchemeLibrary.BuiltinOrder.Where(Function(id) found.Find(id) Is Nothing).ToList()
        Check("look:builtin-nine-schemes", missing.Count = 0 AndAlso found.Schemes.Count = SchemeLibrary.BuiltinOrder.Length,
              "missing: " & String.Join(", ", missing) & "; found " & found.Schemes.Count)
        For Each s In found.Schemes
            If s.FollowsWindows Then
                For Each dark In {True, False}
                    Dim resolved = SchemeLibrary.Effective(s, dark, False)
                    Dim failing = resolved.FailingPairs()
                    Check("look:contrast:" & s.Id & If(dark, ":dark", ":light"), failing.Count = 0, String.Join("; ", failing))
                Next
            Else
                ' The file's own values, not lifted at load: the lift is already in the file.
                Dim failing = s.FailingPairs()
                Check("look:contrast:" & s.Id, failing.Count = 0, String.Join("; ", failing))
                Check("look:effective-is-file:" & s.Id, SchemeLibrary.Effective(s, True, False) Is s)
            End If
        Next
    End Sub

    ' FILEDO-0938: in every built-in scheme with a bar cursor a marked file under it differs from an unmarked
    ' one by more than the left-edge strip: by its ink, or by a plate that stands out of the bar.
    Private Sub CheckMarkedCursorCue()
        Dim found = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing)
        For Each s In found.Schemes
            For Each dark In {True, False}
                Dim shown = SchemeLibrary.Effective(s, dark, False)
                If shown.CursorFrame Then Continue For
                Dim ratio = Function(a As String, b As String) ThemePalette.ContrastRatio(shown.ColorOf(a), shown.ColorOf(b))
                Dim ok = If(shown.NeedsMarkPlate,
                            ratio("mark.text", "surface") >= PanelScheme.TextFloor AndAlso ratio("surface", "cursor.bar") >= PanelScheme.MarkDistinctFloor,
                            ratio("mark.cursor", "cursor.text") >= PanelScheme.MarkDistinctFloor)
                Check("look:marked-cursor-cue:" & s.Id & If(dark, ":dark", ":light"), ok, "plate=" & shown.NeedsMarkPlate)
            Next
        Next
        Dim norton = found.Find("norton-commander")
        Check("look:marked-cursor-cue:norton-plate", norton IsNot Nothing AndAlso norton.NeedsMarkPlate)
    End Sub

    Private Sub CheckUserSchemes(scratch As String)
        Dim builtin = SchemeLibrary.BuiltinFolder
        Dim user = Path.Combine(scratch, "look-user")
        Directory.CreateDirectory(user)
        File.WriteAllText(Path.Combine(user, "broken-json.json"), "{ ""format"": ")
        File.WriteAllText(Path.Combine(user, "no-format.json"), "{ ""name"": ""X"", ""colors"": {} }")
        Dim norton = File.ReadAllText(Path.Combine(builtin, "norton-commander.json"))
        File.WriteAllText(Path.Combine(user, "missing-role.json"), norton.Replace("""jobs.text"": ""#55FFFF""", """age.day"": ""#FFFFFF"""))
        File.WriteAllText(Path.Combine(user, "bad-colour.json"), norton.Replace("""#0000AA""", """blue"""))
        File.WriteAllText(Path.Combine(user, "unknown-role.json"), norton.Replace("""jobs.text""", """jobs.ink"""))
        ' A good user copy of a built-in replaces it; a low-contrast own scheme is lifted.
        File.WriteAllText(Path.Combine(user, "norton-commander.json"), norton.Replace("""Norton Commander""", """My Norton"""))
        File.WriteAllText(Path.Combine(user, "my-grey.json"), norton.Replace("""Norton Commander""", """My grey""").Replace("""text"": ""#55FFFF""", """text"": ""#2020CC"""))
        Dim found = SchemeLibrary.Load(builtin, user)
        Check("look:malformed-refused", found.Refused.Count = 5 AndAlso found.Refused.All(Function(r) r.Contains(": ")),
              String.Join(" | ", found.Refused))
        Dim reasons = String.Join(" | ", found.Refused)
        Check("look:refusal-reasons", reasons.Contains("not valid JSON") AndAlso reasons.Contains("""format""") AndAlso
                                      reasons.Contains("""jobs.text"" is missing") AndAlso reasons.Contains("not ""#RRGGBB""") AndAlso
                                      reasons.Contains("unknown colour role"), reasons)
        Dim mine = found.Find("norton-commander")
        Check("look:user-copy-replaces-builtin", mine IsNot Nothing AndAlso mine.Name = "My Norton" AndAlso mine.Origin = "user" AndAlso
                                                 found.Schemes.Count = SchemeLibrary.BuiltinOrder.Length + 1)
        Dim grey = found.Find("my-grey")
        Dim raw = If(grey Is Nothing, New List(Of String) From {"not loaded"}, grey.FailingPairs())
        Dim lifted = If(grey Is Nothing, raw, SchemeLibrary.Effective(grey, True, False).FailingPairs())
        Check("look:user-scheme-lifted", raw.Count > 0 AndAlso lifted.Count = 0, "raw: " & String.Join("; ", raw) & " / lifted: " & String.Join("; ", lifted))
        CheckMarkedUnderCursor(File.ReadAllText(Path.Combine(builtin, "total-commander-dark.json")))
        Dim big = Path.Combine(user, "huge.json")
        File.WriteAllText(big, New String(" "c, PanelScheme.MaxFileBytes + 1))
        Dim problem As String = Nothing
        Check("look:oversized-refused", PanelScheme.Load(big, "user", problem) Is Nothing AndAlso problem.Contains("larger"), problem)
    End Sub

    ' FILEDO-0925: one red for the mark, the cursor bar and the cursor frame on a black list with a grey
    ' stripe, under both cursor styles. After the lift every pair holds; under the frame the mark stays red.
    Private Sub CheckMarkedUnderCursor(frameJson As String)
        For Each frame In {True, False}
            Dim problem As String = Nothing
            Dim scheme = PanelScheme.Parse(frameJson, "red", "user", problem)
            Dim red = System.Windows.Media.Color.FromRgb(255, 0, 0)
            If scheme IsNot Nothing Then
                scheme.CursorFrame = frame
                scheme.SetColor("surface", System.Windows.Media.Color.FromRgb(0, 0, 0))
                scheme.SetColor("alternate", System.Windows.Media.Color.FromRgb(&H30, &H30, &H30))
                For Each role In {"mark.text", "mark.cursor", "cursor.bar", "cursor.frame"}
                    scheme.SetColor(role, red)
                Next
            End If
            Dim shown = SchemeLibrary.Effective(scheme, True, False)
            Dim failing = If(shown Is Nothing, New List(Of String) From {problem}, shown.FailingPairs())
            Check("look:marked-under-cursor:" & If(frame, "frame", "bar"), failing.Count = 0 AndAlso
                  (Not frame OrElse shown.ColorOf("mark.cursor") = shown.ColorOf("mark.text")), String.Join("; ", failing))
        Next
    End Sub

    Private Sub CheckHighContrast()
        Dim found = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing)
        Dim allReplaced = True
        For Each s In found.Schemes
            Dim hc = SchemeLibrary.Effective(s, True, True)
            If hc.Id <> "high-contrast" OrElse hc.ColorOf("surface") <> SystemColors.WindowColor OrElse
               hc.ColorOf("text") <> SystemColors.WindowTextColor OrElse hc.ColorOf("cursor.bar") <> SystemColors.HighlightColor OrElse
               FileColorRules.RuleIds.Any(AddressOf hc.Has) Then allReplaced = False
        Next
        Check("look:high-contrast-replaces-schemes", allReplaced AndAlso found.Schemes.Count > 0)

        ' FILEDO-0940: a dialog button has a frame of its own ink at rest.
        Dim forced = CommanderWindow.HighContrastForTest
        Try
            CommanderWindow.HighContrastForTest = True
            Dim button = RunDialogParts.MakeButton("x", Function(n) Brushes.White)
            Check("look:high-contrast-dialog-button-framed",
                  button.BorderBrush Is button.Foreground AndAlso button.BorderThickness = New Thickness(1))
        Finally
            CommanderWindow.HighContrastForTest = forced
        End Try
    End Sub

    ' FILEDO-1553: the default button draws its second border pixel as an inner overlay so
    ' toggling Button.IsDefaulted does not change DesiredSize or jump the button row.
    Private Sub CheckDefaultButtonSize()
        Dim field = GetType(Button).GetField("IsDefaultedPropertyKey",
                                             Reflection.BindingFlags.Static Or Reflection.BindingFlags.NonPublic)
        Dim key = TryCast(field?.GetValue(Nothing), DependencyPropertyKey)
        If key Is Nothing Then
            Check("look:default-button-size-stable", False, "IsDefaultedPropertyKey not found")
            Return
        End If
        Dim infinite = New Size(Double.PositiveInfinity, Double.PositiveInfinity)
        Dim forced = CommanderWindow.HighContrastForTest
        Try
            For Each hc In {False, True}
                CommanderWindow.HighContrastForTest = hc
                Dim btn = RunDialogParts.MakeButton("Done", Function(n) Brushes.White)
                btn.IsDefault = True
                btn.ApplyTemplate()
                Dim face = TryCast(btn.Template?.FindName("Face", btn), Border)
                Dim ring = TryCast(btn.Template?.FindName("DefaultRing", btn), Border)

                btn.SetValue(key, False)
                btn.InvalidateMeasure()
                btn.Measure(infinite)
                Dim sizeOff = btn.DesiredSize
                Dim faceOff = If(face IsNot Nothing, face.BorderThickness, New Thickness(-1))
                Dim ringOff = If(ring IsNot Nothing, ring.BorderThickness, New Thickness(-1))

                btn.SetValue(key, True)
                btn.InvalidateMeasure()
                btn.Measure(infinite)
                Dim sizeOn = btn.DesiredSize
                Dim faceOn = If(face IsNot Nothing, face.BorderThickness, New Thickness(-1))
                Dim ringOn = If(ring IsNot Nothing, ring.BorderThickness, New Thickness(-1))

                btn.SetValue(key, False)
                btn.InvalidateMeasure()
                btn.Measure(infinite)
                Dim sizeBack = btn.DesiredSize
                Dim ringBack = If(ring IsNot Nothing, ring.BorderThickness, New Thickness(-1))

                Dim ok = sizeOff.Width > 0 AndAlso sizeOff.Height > 0 AndAlso
                         sizeOn = sizeOff AndAlso sizeBack = sizeOff AndAlso
                         face IsNot Nothing AndAlso ring IsNot Nothing AndAlso
                         faceOn = faceOff AndAlso
                         ringOff = New Thickness(0) AndAlso
                         ringOn = New Thickness(1) AndAlso
                         ringBack = New Thickness(0)
                Dim mode = If(hc, "high-contrast", "normal")
                Check("look:default-button-size-stable:" & mode, ok,
                      $"off={sizeOff.Width:0.##}x{sizeOff.Height:0.##} on={sizeOn.Width:0.##}x{sizeOn.Height:0.##} back={sizeBack.Width:0.##}x{sizeBack.Height:0.##} face={faceOff}->{faceOn} ring={ringOff}->{ringOn}->{ringBack}")
            Next
        Finally
            CommanderWindow.HighContrastForTest = forced
        End Try
    End Sub

    Private Sub CheckRules()
        Dim problem As String = Nothing
        Dim colours = String.Join(", ", FileColorRules.RuleIds.Select(Function(id) """" & id & """: ""#FFFFFF"""))
        Dim json = File.ReadAllText(Path.Combine(SchemeLibrary.BuiltinFolder, "norton-commander.json")).
            Replace("""jobs.text"": ""#55FFFF""", """jobs.text"": ""#55FFFF"", " & colours)
        Dim all = PanelScheme.Parse(json, "rules", "user", problem)
        Dim now = New DateTime(2026, 12, 17, 12, 0, 0, DateTimeKind.Local)
        Dim old = now.AddDays(-30)
        Dim cases = New List(Of (Item As PanelItem, Expected As String)) From {
            (New PanelItem("photo.JPG", 1, old, False), "kind.picture"),
            (New PanelItem("film.mkv", 1, old, False), "kind.video"),
            (New PanelItem("song.flac", 1, old, False), "kind.audio"),
            (New PanelItem("report.docx", 1, old, False), "kind.document"),
            (New PanelItem("report.pdf", 1, old, False), "kind.book"),
            (New PanelItem("list.m3u8", 1, old, False), "kind.stream"),
            (New PanelItem("backup.7z", 1, old, False), "kind.archive"),
            (New PanelItem("setup.exe", 1, old, False), Nothing),
            (New PanelItem("run.ps1", 1, old, False), Nothing),
            (New PanelItem("notes.xyz", 1, old, False), Nothing),
            (New PanelItem("fresh.zip", 1, now.AddMinutes(-3), False), "age.minutes"),
            (New PanelItem("recent.jpg", 1, now.AddMinutes(-40), False), "age.hour"),
            (New PanelItem("today", 0, now.AddHours(-5), True), "age.day"),
            (New PanelItem("folder.jpg", 0, old, True), Nothing),
            (PanelItem.Parent(), Nothing)}
        Dim rules As New FileColorRules()
        Dim wrong = cases.Where(Function(c) rules.Classify(c.Item, now, all) <> c.Expected).Select(Function(c) c.Item.Name & "->" & If(rules.Classify(c.Item, now, all), "none")).ToList()
        Check("look:rules-classify", all IsNot Nothing AndAlso wrong.Count = 0, If(problem, String.Join("; ", wrong)))
        ' A rule turned off lets the next one win; a scheme without age colours falls through to the kind.
        rules.SetOn("age.minutes", False)
        Dim fresh = cases.Single(Function(c) c.Item.Name = "fresh.zip").Item
        Dim dn = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, Nothing).Find("dos-navigator-light")
        Check("look:rules-off-and-fallthrough", rules.Classify(fresh, now, all) = "age.hour" AndAlso
                                                New FileColorRules().Classify(fresh, now, dn) = "kind.archive")
        Dim store As New SettingsStore(Path.Combine(Path.GetTempPath(), "filedo_commander_rules_" & Guid.NewGuid().ToString("N")), "SELFTEST-PC")
        rules.Write(store.SharedPart)
        Check("look:rules-setting-roundtrip", Not FileColorRules.Read(store.SharedPart).IsOn("age.minutes") AndAlso
                                              FileColorRules.Read(store.SharedPart).IsOn("kind.picture"))
    End Sub

    ' ---- FILEDO-1543: the editable colour rules (FILEDO-1525) ------------------------------------------------------
    ' Matching by extension mask, kind, attribute and age; add, edit, reorder, delete and toggle through the File
    ' colours page operations with the stored settings read back; the migration of colours.rulesOff and
    ' colours.tcRules; the open predicate point. No window is shown and only scratch settings are written.
    Friend Sub RunColourRules(scratch As String)
        CheckRuleMasks()
        CheckRuleKinds()
        CheckRuleAttributes()
        CheckRuleAges()
        CheckRuleCombined()
        CheckRuleListEditing(scratch)
        CheckRuleMigration(scratch)
        CheckRulePredicatePoint(scratch)
    End Sub

    Private Function RulesNow() As DateTime
        Return New DateTime(2026, 12, 17, 12, 0, 0, DateTimeKind.Local)
    End Function

    Private Function RuleRow(name As String, modified As DateTime, Optional isFolder As Boolean = False,
                             Optional attributes As FileAttributes = FileAttributes.Normal) As PanelItem
        Return New PanelItem(name, 1, modified, isFolder, attributes)
    End Function

    ' A scheme that names a colour for every shipped rule and for each extra slot, as the list editor leaves one.
    Private Function RulesScheme(ParamArray extraSlots As String()) As PanelScheme
        Dim problem As String = Nothing
        Dim colours = String.Join(", ", FileColorRules.RuleIds.Select(Function(id) """" & id & """: ""#FFFFFF"""))
        Dim json = File.ReadAllText(Path.Combine(SchemeLibrary.BuiltinFolder, "norton-commander.json")).
            Replace("""jobs.text"": ""#55FFFF""", """jobs.text"": ""#55FFFF"", " & colours)
        Dim scheme = PanelScheme.Parse(json, "rules", "user", problem)
        If scheme IsNot Nothing Then
            For Each slot In extraSlots
                scheme.SetColor(slot, Color.FromRgb(&HAA, &HBB, &HCC))
            Next
        End If
        Return scheme
    End Function

    ' What a later run sees: the file is saved and read again from the disk (a number held in memory is not the
    ' number read back from the file).
    Private Sub Settle(file As SettingsStore.SettingsFile)
        file.Save()
        file.Reload()
    End Sub

    Private Function AsRead(o As JsonObject) As JsonObject
        Return DirectCast(JsonNode.Parse(o.ToJsonString()), JsonObject)
    End Function

    Private Function RuleDump(list As ColourRuleList) As String
        Return If(list Is Nothing, "none", String.Join("|", list.Entries.Select(Function(x) x.ToJson().ToJsonString())))
    End Function

    Private Function RuleIdsOf(list As ColourRuleList) As String
        Return If(list Is Nothing, "none", String.Join(",", list.Entries.Select(Function(x) x.Id)))
    End Function

    ' Collects the conditions that did not match as wanted.
    Private NotInheritable Class RuleExpect
        Public ReadOnly Failed As New List(Of String)()
        Private ReadOnly _now As DateTime

        Public Sub New(now As DateTime)
            _now = now
        End Sub

        Public Sub Holds(label As String, condition As IColourCondition, item As PanelItem, wanted As Boolean)
            If condition.Matches(item, _now) <> wanted Then Failed.Add(label & " (" & item.Name & ")")
        End Sub

        Public Function Report() As String
            Return String.Join("; ", Failed)
        End Function
    End Class

    ' A condition type of the tests' own, registered through the open predicate point (what FILEDO P03 will do).
    Private NotInheritable Class MinSizeCondition
        Implements IColourCondition

        Public Const KindName As String = "selftest.minsize"
        Public ReadOnly Property Bytes As Long

        Public Sub New(bytes As Long)
            Me.Bytes = bytes
        End Sub

        Public ReadOnly Property Kind As String Implements IColourCondition.Kind
            Get
                Return KindName
            End Get
        End Property

        Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
            Return Not item.IsFolder AndAlso item.Size >= Bytes
        End Function

        Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
            Return New JsonObject() From {{"kind", KindName}, {"bytes", Bytes}}
        End Function
    End Class

    Private Sub CheckRuleMasks()
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        Dim e As New RuleExpect(now)
        Dim jpg As New MaskCondition("jpg", "")
        e.Holds("bare extension", jpg, RuleRow("photo.JPG", old), True)
        e.Holds("bare extension, other file", jpg, RuleRow("photo.png", old), False)
        e.Holds("dotted extension", New MaskCondition(".jpg", ""), RuleRow("a.jpg", old), True)
        Dim several As New MaskCondition("jpg; png,*.gif", "")
        For Each name In {"a.jpg", "a.PNG", "a.gif"}
            e.Holds("several masks", several, RuleRow(name, old), True)
        Next
        e.Holds("several masks, other file", several, RuleRow("a.bmp", old), False)
        Dim logs As New MaskCondition("*.log", "debug*")
        e.Holds("wildcard", logs, RuleRow("app.log", old), True)
        e.Holds("wildcard, upper case", logs, RuleRow("APP.LOG", old), True)
        e.Holds("wildcard, other extension", logs, RuleRow("app.txt", old), False)
        e.Holds("exclude", logs, RuleRow("debug.log", old), False)
        e.Holds("full name", New MaskCondition("readme.md", ""), RuleRow("README.md", old), True)
        e.Holds("full name, other file", New MaskCondition("readme.md", ""), RuleRow("notes.md", old), False)
        e.Holds("question mark", New MaskCondition("a?.txt", ""), RuleRow("ab.txt", old), True)
        e.Holds("question mark, longer", New MaskCondition("a?.txt", ""), RuleRow("abc.txt", old), False)
        e.Holds("empty include", New MaskCondition("", ""), RuleRow("a.txt", old), False)
        e.Holds("exclude alone", New MaskCondition("", "*.log"), RuleRow("a.log", old), False)
        Check("look:colour-rules-mask", e.Failed.Count = 0, e.Report())
    End Sub

    Private Sub CheckRuleKinds()
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        Dim e As New RuleExpect(now)
        Dim samples = {("kind.picture", "a.png"), ("kind.video", "a.mkv"), ("kind.audio", "a.flac"), ("kind.book", "a.epub"),
                       ("kind.document", "a.docx"), ("kind.stream", "a.m3u8"), ("kind.archive", "a.zip")}
        For Each own In samples
            Dim condition As New KindCondition(own.Item1)
            For Each other In samples
                e.Holds(own.Item1 & " on " & other.Item2, condition, RuleRow(other.Item2, old), own.Item1 = other.Item1)
            Next
            e.Holds(own.Item1 & " on an unknown file", condition, RuleRow("setup.exe", old), False)
            e.Holds(own.Item1 & " on a folder", condition, RuleRow("dir" & Path.GetExtension(own.Item2), old, True), False)
            e.Holds(own.Item1 & " on the parent row", condition, PanelItem.Parent(), False)
        Next
        e.Holds("download suffix", New KindCondition("kind.video"), RuleRow("a.mkv.download", old), True)
        e.Holds("junk", New KindCondition("kind.document"), RuleRow("a.tmp", old), False)
        Check("look:colour-rules-kind", e.Failed.Count = 0, e.Report())
    End Sub

    Private Sub CheckRuleAttributes()
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        Dim e As New RuleExpect(now)
        Dim hidden As New AttributeCondition("hidden")
        e.Holds("hidden", hidden, RuleRow("a", old, False, FileAttributes.Hidden Or FileAttributes.Archive), True)
        e.Holds("hidden, archive only", hidden, RuleRow("a", old, False, FileAttributes.Archive), False)
        e.Holds("hidden, none", hidden, RuleRow("a", old), False)
        Dim both As New AttributeCondition(" Hidden ; READONLY ")
        e.Holds("two flags, one present", both, RuleRow("a", old, False, FileAttributes.Hidden), False)
        e.Holds("two flags, both present", both, RuleRow("a", old, False, FileAttributes.Hidden Or FileAttributes.ReadOnly), True)
        e.Holds("system", New AttributeCondition("system"), RuleRow("a", old, False, FileAttributes.System), True)
        e.Holds("system, absent", New AttributeCondition("system"), RuleRow("a", old, False, FileAttributes.Hidden), False)
        e.Holds("readonly", New AttributeCondition("readonly"), RuleRow("a", old, False, FileAttributes.ReadOnly), True)
        e.Holds("archive", New AttributeCondition("archive"), RuleRow("a", old, False, FileAttributes.Archive), True)
        e.Holds("symlink", New AttributeCondition("symlink"), RuleRow("a", old, False, FileAttributes.ReparsePoint), True)
        e.Holds("symlink, plain file", New AttributeCondition("symlink"), RuleRow("a", old), False)
        e.Holds("folder", New AttributeCondition("folder"), RuleRow("d", old, True), True)
        e.Holds("folder, a file", New AttributeCondition("folder"), RuleRow("d", old), False)
        Dim hiddenFolder As New AttributeCondition("hidden,folder")
        e.Holds("hidden folder", hiddenFolder, RuleRow("d", old, True, FileAttributes.Hidden Or FileAttributes.Directory), True)
        e.Holds("visible folder", hiddenFolder, RuleRow("d", old, True, FileAttributes.Directory), False)
        e.Holds("hidden file", hiddenFolder, RuleRow("d", old, False, FileAttributes.Hidden), False)
        Dim everything = FileAttributes.Hidden Or FileAttributes.System Or FileAttributes.ReadOnly Or FileAttributes.Archive Or FileAttributes.ReparsePoint
        e.Holds("no flags", New AttributeCondition(""), RuleRow("a", old, True, everything), False)
        e.Holds("unknown flag", New AttributeCondition("bogus"), RuleRow("a", old, True, everything), False)
        Check("look:colour-rules-attribute", e.Failed.Count = 0 AndAlso both.Flags = "hidden,readonly", e.Report() & " flags=" & both.Flags)
    End Sub

    Private Sub CheckRuleAges()
        Dim now = RulesNow()
        Dim e As New RuleExpect(now)
        Dim hour As New AgeCondition(TimeSpan.FromHours(1))
        e.Holds("a minute ago", hour, RuleRow("a", now.AddMinutes(-1)), True)
        e.Holds("59 minutes", hour, RuleRow("a", now.AddMinutes(-59)), True)
        e.Holds("exactly an hour", hour, RuleRow("a", now.AddHours(-1)), True)
        e.Holds("61 minutes", hour, RuleRow("a", now.AddMinutes(-61)), False)
        e.Holds("30 days", hour, RuleRow("a", now.AddDays(-30)), False)
        e.Holds("in the future", hour, RuleRow("a", now.AddMinutes(5)), False)
        e.Holds("a folder", hour, RuleRow("d", now.AddMinutes(-5), True), True)
        Dim ninety As New AgeCondition(TimeSpan.FromSeconds(90))
        e.Holds("90 s, inside", ninety, RuleRow("a", now.AddSeconds(-60)), True)
        e.Holds("90 s, outside", ninety, RuleRow("a", now.AddSeconds(-120)), False)
        Dim day As New AgeCondition(TimeSpan.FromDays(1))
        e.Holds("a day, inside", day, RuleRow("a", now.AddHours(-23)), True)
        e.Holds("a day, outside", day, RuleRow("a", now.AddHours(-25)), False)
        Check("look:colour-rules-age", e.Failed.Count = 0, e.Report())
    End Sub

    ' Several conditions of one rule all hold; a rule with none colours nothing; every condition is stored and
    ' read back as the same condition.
    Private Sub CheckRuleCombined()
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        Dim entry As New ColourRuleEntry() With {.Id = "probe", .Name = "Fresh logs", .Slot = "probe"}
        entry.Conditions.Add(New MaskCondition("*.log", ""))
        entry.Conditions.Add(New AgeCondition(TimeSpan.FromHours(1)))
        Dim two = entry.Matches(RuleRow("a.log", now.AddMinutes(-5)), now) AndAlso
                  Not entry.Matches(RuleRow("a.log", old), now) AndAlso
                  Not entry.Matches(RuleRow("a.txt", now.AddMinutes(-5)), now)
        entry.Conditions.Add(New AttributeCondition("hidden"))
        Dim three = Not entry.Matches(RuleRow("a.log", now.AddMinutes(-5)), now) AndAlso
                    entry.Matches(RuleRow("a.log", now.AddMinutes(-5), False, FileAttributes.Hidden), now)
        Dim none As New ColourRuleEntry() With {.Id = "none"}
        Dim empty = Not none.Matches(RuleRow("a.log", now), now)
        Check("look:colour-rules-combined", two AndAlso three AndAlso empty, $"two={two} three={three} empty={empty}")

        Dim bad As New List(Of String)()
        For Each c As IColourCondition In New IColourCondition() {New MaskCondition("*.log jpg", "tmp*"), New KindCondition("kind.audio"),
                                                                  New AttributeCondition("hidden,folder"), New AgeCondition(TimeSpan.FromMinutes(90))}
            Dim back = ColourConditions.FromJson(AsRead(c.ToJson()))
            If back.GetType() IsNot c.GetType() OrElse back.ToJson().ToJsonString() <> c.ToJson().ToJsonString() Then bad.Add(c.Kind)
        Next
        Check("look:colour-rules-condition-roundtrip", bad.Count = 0, String.Join(", ", bad))
    End Sub

    Private Sub CheckRuleListEditing(scratch As String)
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        Dim folder = Path.Combine(scratch, "colour-rules-edit")
        Dim store As New SettingsStore(folder, "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            Dim rules = w.Rules
            If rules Is Nothing Then
                Check("look:colour-rules-add", False, "the window holds no rule list")
                Return
            End If
            Dim reread = Function() ColourRuleList.Read(New SettingsStore(folder, "SELFTEST-PC").SharedPart)
            Dim moveTo = Function(id As String, target As Integer) As Boolean
                             Dim moved = True
                             Do While moved
                                 Dim index = rules.Model.Entries.FindIndex(Function(x) x.Id = id)
                                 If index = target Then Exit Do
                                 moved = SettingsPageFileColours.Move(w, {id}, If(index > target, -1, 1))
                             Loop
                             Return rules.Model.Entries.FindIndex(Function(x) x.Id = id) = target
                         End Function
            Dim shipped = rules.Model.Entries.Select(Function(x) x.Id).ToList()
            Dim field As String = Nothing

            ' ---- add: new rules go to the end, with their own id and slot, and are stored ----
            Dim pLogs = SettingsPageFileColours.SaveRule(w, Nothing, "Logs", "*.log", "", "", "", "", field)
            Dim pHidden = SettingsPageFileColours.SaveRule(w, Nothing, "Hidden folders", "", "", "", "hidden,folder", "", field)
            Dim pFresh = SettingsPageFileColours.SaveRule(w, Nothing, "Fresh pictures", "", "", "kind.picture", "", "60", field)
            Dim pPics = SettingsPageFileColours.SaveRule(w, Nothing, "Pics", "jpg png", "", "", "", "", field)
            Dim added = rules.Model.Entries.Skip(shipped.Count).ToList()
            Dim addOk = pLogs Is Nothing AndAlso pHidden Is Nothing AndAlso pFresh Is Nothing AndAlso pPics Is Nothing AndAlso
                        added.Count = 4 AndAlso added(0).Name = "Logs" AndAlso added(1).Name = "Hidden folders" AndAlso
                        added(2).Name = "Fresh pictures" AndAlso added(3).Name = "Pics" AndAlso
                        added.All(Function(x) x.Origin = ColourRuleEntry.OriginUser AndAlso x.Enabled AndAlso x.Slot = x.Id AndAlso
                                              x.Id.StartsWith("user.", StringComparison.Ordinal)) AndAlso
                        added.Select(Function(x) x.Id).Distinct().Count() = 4 AndAlso
                        String.Join(",", rules.Model.Entries.Take(shipped.Count).Select(Function(x) x.Id)) = String.Join(",", shipped)
            Dim storedAdd = RuleDump(reread()) = RuleDump(rules.Model)
            Check("look:colour-rules-add", addOk AndAlso storedAdd,
                  $"added={added.Count} problems={pLogs}/{pHidden}/{pFresh}/{pPics} stored={storedAdd}")
            If added.Count <> 4 Then Return
            Dim logsId = added(0).Id
            Dim hiddenId = added(1).Id
            Dim freshId = added(2).Id
            Dim picsId = added(3).Id
            Dim scheme = RulesScheme(added.Select(Function(x) x.Slot).ToArray())
            Dim logsSlot = added(0).Slot
            Dim hiddenSlot = added(1).Slot
            Dim freshSlot = added(2).Slot
            Dim picsSlot = added(3).Slot
            Dim hiddenFolder = RuleRow("secret", old, True, FileAttributes.Hidden Or FileAttributes.Directory)
            Dim shown = Function(item As PanelItem) If(rules.Classify(item, now, scheme), "none")
            Dim newPic = RuleRow("new.jpg", now.AddMinutes(-1))
            Dim oldPic = RuleRow("old.jpg", old)
            Dim latePic = RuleRow("late.jpg", now.AddMinutes(-61))
            Dim classifyAdd = shown(RuleRow("app.log", old)) = logsSlot AndAlso shown(hiddenFolder) = hiddenSlot AndAlso
                              shown(newPic) = "age.minutes" AndAlso shown(oldPic) = "kind.picture" AndAlso
                              shown(RuleRow("app.dat", old)) = "none"
            Dim seen = shown(RuleRow("app.log", old)) & "/" & shown(hiddenFolder) & "/" & shown(newPic) & "/" & shown(oldPic)
            Check("look:colour-rules-add-classify", classifyAdd, seen)

            ' ---- a refused rule changes nothing ----
            Dim beforeDump = RuleDump(rules.Model)
            Dim fNone As String = Nothing, fName As String = Nothing, fAttr As String = Nothing
            Dim fAge As String = Nothing, fZero As String = Nothing, fExcl As String = Nothing, fEdit As String = Nothing
            Dim rNone = SettingsPageFileColours.SaveRule(w, Nothing, "Nothing", "", "", "", "", "", fNone)
            Dim rName = SettingsPageFileColours.SaveRule(w, Nothing, "", "*.log", "", "", "", "", fName)
            Dim rAttr = SettingsPageFileColours.SaveRule(w, Nothing, "Bad", "", "", "", "bogus", "", fAttr)
            Dim rAge = SettingsPageFileColours.SaveRule(w, Nothing, "Bad", "*.log", "", "", "", "abc", fAge)
            Dim rZero = SettingsPageFileColours.SaveRule(w, Nothing, "Bad", "*.log", "", "", "", "0", fZero)
            Dim rExcl = SettingsPageFileColours.SaveRule(w, Nothing, "Bad", "", "tmp*", "", "", "", fExcl)
            Dim rEdit = SettingsPageFileColours.SaveRule(w, logsId, "Logs", "", "", "", "", "", fEdit)
            Dim refused = rNone IsNot Nothing AndAlso rName IsNot Nothing AndAlso rAttr IsNot Nothing AndAlso rAge IsNot Nothing AndAlso
                          rZero IsNot Nothing AndAlso rExcl IsNot Nothing AndAlso rEdit IsNot Nothing AndAlso
                          fNone = "include" AndAlso fName = "name" AndAlso fAttr = "attr" AndAlso fAge = "age" AndAlso
                          fZero = "age" AndAlso fExcl = "include" AndAlso fEdit = "include"
            Check("look:colour-rules-add-refused", refused AndAlso RuleDump(rules.Model) = beforeDump AndAlso RuleDump(reread()) = beforeDump,
                  $"fields={fNone}/{fName}/{fAttr}/{fAge}/{fZero}/{fExcl}/{fEdit}")

            ' ---- edit: same id, slot and place; a condition the dialog does not show stays ----
            Dim ghost = ColourConditions.FromJson(New JsonObject() From {{"kind", "selftest.unregistered"}, {"level", 7}})
            rules.Model.Find(logsId).Conditions.Add(ghost)
            Dim placeBefore = rules.Model.Entries.FindIndex(Function(x) x.Id = logsId)
            Dim countBefore = rules.Model.Entries.Count
            Dim pEdit = SettingsPageFileColours.SaveRule(w, logsId, "Log files", "*.log *.dat", "debug*", "", "", "", fEdit)
            Dim edited = rules.Model.Find(logsId)
            Dim editOk = pEdit Is Nothing AndAlso edited IsNot Nothing AndAlso edited.Name = "Log files" AndAlso edited.Slot = logsId AndAlso
                         rules.Model.Entries.FindIndex(Function(x) x.Id = logsId) = placeBefore AndAlso rules.Model.Entries.Count = countBefore AndAlso
                         edited.Conditions.OfType(Of MaskCondition)().Where(Function(m) m.Include = "*.log *.dat" AndAlso m.Exclude = "debug*").Count() = 1 AndAlso
                         edited.Conditions.Where(Function(c) c.Kind = "selftest.unregistered").Count() = 1
            Dim editStored = RuleDump(reread()) = RuleDump(rules.Model)
            ' The unknown condition never matches, so it is taken off again before the colours are tried.
            edited.Conditions.Remove(ghost)
            w.KeepRules()
            Dim editClassify = shown(RuleRow("app.dat", old)) = logsSlot AndAlso shown(RuleRow("app.log", old)) = logsSlot AndAlso
                               shown(RuleRow("debug.log", old)) = "none"
            Check("look:colour-rules-edit", editOk AndAlso editStored AndAlso editClassify AndAlso RuleDump(reread()) = RuleDump(rules.Model),
                  $"edit={editOk} stored={editStored} classify={editClassify} problem={pEdit}")

            ' ---- toggle: a rule that is off lets the next one win; the old switch is still written ----
            SettingsPageFileColours.SetEnabled(w, logsId, False)
            Dim offOk = Not rules.Model.Find(logsId).Enabled AndAlso Not reread().Find(logsId).Enabled AndAlso shown(RuleRow("app.log", old)) = "none"
            SettingsPageFileColours.SetEnabled(w, logsId, True)
            Dim onOk = rules.Model.Find(logsId).Enabled AndAlso reread().Find(logsId).Enabled AndAlso shown(RuleRow("app.log", old)) = logsSlot
            Dim zip = RuleRow("fresh.zip", now.AddMinutes(-3))
            Dim minutesOn = shown(zip) = "age.minutes"
            SettingsPageFileColours.SetEnabled(w, "age.minutes", False)
            Dim switchText = New SettingsStore(folder, "SELFTEST-PC").SharedPart.GetString(FileColorRules.OffSetting, "")
            Dim minutesOff = shown(zip) = "age.hour" AndAlso switchText.Split(","c).Contains("age.minutes")
            SettingsPageFileColours.SetEnabled(w, "age.minutes", True)
            Dim backOn = shown(zip) = "age.minutes" AndAlso Not New SettingsStore(folder, "SELFTEST-PC").SharedPart.GetString(FileColorRules.OffSetting, "").Split(","c).Contains("age.minutes")
            Dim dumpBefore = RuleDump(rules.Model)
            SettingsPageFileColours.SetEnabled(w, "no.such.rule", False)
            Check("look:colour-rules-toggle", offOk AndAlso onOk AndAlso minutesOn AndAlso minutesOff AndAlso backOn AndAlso RuleDump(rules.Model) = dumpBefore,
                  $"off={offOk} on={onOk} minutes={minutesOn}/{minutesOff}/{backOn} switches='{switchText}'")

            ' ---- reorder: the first rule that fits wins, so the order decides the colour ----
            Dim idsBefore = rules.Model.Entries.Select(Function(x) x.Id).ToList()
            Dim topOk = moveTo(freshId, 0)
            Dim secondOk = moveTo(picsId, 1)
            Dim expected = {freshId, picsId}.Concat(idsBefore.Where(Function(i) i <> freshId AndAlso i <> picsId)).ToList()
            Dim orderOk = topOk AndAlso secondOk AndAlso RuleIdsOf(rules.Model) = String.Join(",", expected)
            Dim reorderClassify = shown(newPic) = freshSlot AndAlso shown(latePic) = picsSlot AndAlso shown(oldPic) = picsSlot AndAlso
                                  shown(RuleRow("song.mp3", old)) = "kind.audio" AndAlso shown(RuleRow("fresh.zip", now.AddMinutes(-3))) = "age.minutes"
            Dim lastId = rules.Model.Entries.Last().Id
            Dim edges = Not SettingsPageFileColours.Move(w, {freshId}, -1) AndAlso Not SettingsPageFileColours.Move(w, {lastId}, 1) AndAlso
                        Not SettingsPageFileColours.Move(w, {freshId, picsId}, 1) AndAlso Not SettingsPageFileColours.Move(w, {"no.such.rule"}, 1)
            Check("look:colour-rules-reorder", orderOk AndAlso reorderClassify AndAlso edges AndAlso RuleIdsOf(reread()) = RuleIdsOf(rules.Model),
                  $"order={orderOk} classify={reorderClassify} edges={edges} new={shown(newPic)} late={shown(latePic)}")

            ' ---- delete: a deleted rule stays deleted, a shipped one too ----
            Dim countAll = rules.Model.Entries.Count
            Dim gone = SettingsPageFileColours.Remove(w, {hiddenId})
            Dim missing = SettingsPageFileColours.Remove(w, {"user.nonexistent"})
            Dim two = SettingsPageFileColours.Remove(w, {logsId, picsId})
            Dim deleteUser = gone AndAlso Not missing AndAlso Not two AndAlso rules.Model.Find(hiddenId) Is Nothing AndAlso
                             rules.Model.Find(logsId) IsNot Nothing AndAlso rules.Model.Entries.Count = countAll - 1 AndAlso
                             reread().Find(hiddenId) Is Nothing AndAlso shown(hiddenFolder) = "none"
            Dim archive = RuleRow("backup.7z", old)
            Dim archiveBefore = shown(archive)
            Dim goneShipped = SettingsPageFileColours.Remove(w, {"kind.archive"})
            Dim fresh = FileColorRules.Read(New SettingsStore(folder, "SELFTEST-PC").SharedPart)
            Dim deleteShipped = archiveBefore = "kind.archive" AndAlso goneShipped AndAlso shown(archive) = "none" AndAlso
                                fresh.Model.Find("kind.archive") Is Nothing AndAlso fresh.Model.Find("kind.video") IsNot Nothing AndAlso
                                RuleIdsOf(fresh.Model) = RuleIdsOf(rules.Model)
            Check("look:colour-rules-delete", deleteUser AndAlso deleteShipped,
                  $"user={deleteUser} shipped={deleteShipped} before={archiveBefore}")
        Finally
            w.Close()
        End Try
    End Sub

    ' The one-way, idempotent migration: the old per-rule switches and the Total Commander rules turn into list
    ' entries, nothing of the old settings is lost or rewritten, and a second read changes nothing.
    Private Sub CheckRuleMigration(scratch As String)
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        Dim scheme = RulesScheme()
        Dim folder = Path.Combine(scratch, "colour-rules-migrate")

        ' ---- the old switches ----
        Dim sh = New SettingsStore(folder, "SELFTEST-PC").SharedPart
        sh.SetString(FileColorRules.OffSetting, "age.hour, kind.video, kind.program")
        Dim first = FileColorRules.Read(sh)
        Dim switchesOk = RuleIdsOf(first.Model) = String.Join(",", FileColorRules.RuleIds) AndAlso
                         Not first.IsOn("age.hour") AndAlso Not first.IsOn("kind.video") AndAlso
                         first.IsOn("age.minutes") AndAlso first.IsOn("kind.picture") AndAlso
                         first.Model.Entries.All(Function(x) x.Origin = ColourRuleEntry.OriginDefault) AndAlso
                         sh.GetNode(ColourRuleList.Setting) Is Nothing
        Dim classifyOk = first.Classify(RuleRow("film.mkv", old), now, scheme) Is Nothing AndAlso
                         first.Classify(RuleRow("photo.jpg", old), now, scheme) = "kind.picture" AndAlso
                         first.Classify(RuleRow("a.zip", now.AddMinutes(-30)), now, scheme) = "age.day"
        Check("look:colour-rules-migrate-switches", switchesOk AndAlso classifyOk, $"switches={switchesOk} classify={classifyOk}")

        first.Write(sh)
        Settle(sh)
        Dim written = sh.GetNode(ColourRuleList.Setting).ToJsonString()
        Dim second = FileColorRules.Read(sh)
        second.Write(sh)
        Settle(sh)
        Dim third = FileColorRules.Read(sh)
        Dim stable = RuleDump(second.Model) = RuleDump(first.Model) AndAlso RuleDump(third.Model) = RuleDump(first.Model) AndAlso
                     sh.GetNode(ColourRuleList.Setting).ToJsonString() = written AndAlso
                     sh.GetString(FileColorRules.OffSetting, "") = "age.hour,kind.video" AndAlso Not third.IsOn("age.hour")

        ' ---- the Total Commander rules ----
        Dim tcFile = New SettingsStore(folder & "-tc", "SELFTEST-PC").SharedPart
        tcFile.SetString(FileColorRules.OffSetting, "kind.audio")
        Dim tcRules As New JsonArray()
        tcRules.Add(New JsonObject() From {{"search", "logs"}, {"color", "#112233"}, {"masks", "*.log"}, {"flags", ""}})
        tcRules.Add(New JsonObject() From {{"search", "no colour"}, {"masks", "*.bad"}, {"flags", ""}})
        tcRules.Add(New JsonObject() From {{"search", "temp"}, {"color", "#445566"}, {"masks", "*.tmp *.bak|keep*"}, {"flags", ""}})
        tcFile.SetNode(TcTakeover.RulesSetting, tcRules)
        Settle(tcFile)
        Dim tcBefore = tcFile.GetNode(TcTakeover.RulesSetting).ToJsonString()
        Dim read1 = FileColorRules.Read(tcFile)
        Dim list1 = read1.Model.Entries
        Dim tcTop = list1.Count = FileColorRules.RuleIds.Length + 2 AndAlso
                    list1(0).Id = "tc.1" AndAlso list1(0).Slot = "tc:#112233" AndAlso list1(0).Origin = ColourRuleEntry.OriginTc AndAlso
                    list1(1).Id = "tc.2" AndAlso list1(1).Slot = "tc:#445566" AndAlso list1(1).Origin = ColourRuleEntry.OriginTc AndAlso
                    String.Join(",", list1.Skip(2).Select(Function(x) x.Id)) = String.Join(",", FileColorRules.RuleIds) AndAlso
                    Not read1.IsOn("kind.audio") AndAlso read1.IsOn("kind.video")
        Dim tcMatch = list1(0).Matches(RuleRow("a.log", old), now) AndAlso Not list1(0).Matches(RuleRow("a.txt", old), now) AndAlso
                      list1(1).Matches(RuleRow("a.tmp", old), now) AndAlso Not list1(1).Matches(RuleRow("keep.tmp", old), now)
        Dim viaList = read1.Model.Classify(RuleRow("a.log", old), now, scheme, True) = "tc:#112233" AndAlso
                      read1.Model.Classify(RuleRow("a.log", old), now, scheme, False) Is Nothing
        read1.Own = TcColorRules.Read(tcFile)
        Dim viaOwn = read1.Classify(RuleRow("a.log", old), now, scheme) = "tc:#112233" AndAlso
                     read1.Classify(RuleRow("a.tmp", old), now, scheme) = "tc:#445566" AndAlso
                     read1.Classify(RuleRow("keep.tmp", old), now, scheme) Is Nothing
        Dim untouched = tcFile.GetNode(TcTakeover.RulesSetting).ToJsonString() = tcBefore
        Check("look:colour-rules-migrate-tc", tcTop AndAlso tcMatch AndAlso viaList AndAlso viaOwn AndAlso untouched,
              $"top={tcTop} match={tcMatch} list={viaList} own={viaOwn} untouched={untouched}")

        ' ---- FILEDO-1525: TC rules evaluated through Model honour toggle, reorder, deletion and the scheme switch ----
        Dim liveTc = FileColorRules.Read(tcFile)
        liveTc.UseTcFromModel = True
        Dim tcInit = liveTc.Classify(RuleRow("a.log", old), now, scheme) = "tc:#112233"
        liveTc.SetOn("tc.1", False)
        Dim tcToggledOff = liveTc.Classify(RuleRow("a.log", old), now, scheme) Is Nothing
        liveTc.SetOn("tc.1", True)
        Dim userTop As New ColourRuleEntry() With {.Id = "user.overtc", .Name = "Over TC", .Slot = "user.overtc", .Origin = ColourRuleEntry.OriginUser}
        userTop.Conditions.Add(New MaskCondition("*.log", ""))
        liveTc.Model.Entries.Insert(0, userTop)
        Dim tcScheme = RulesScheme("user.overtc")
        Dim tcReordered = liveTc.Classify(RuleRow("a.log", old), now, tcScheme) = "user.overtc"
        liveTc.Model.Entries.RemoveAll(Function(x) x.Id = "tc.1" OrElse x.Id = "user.overtc")
        Dim tcDeleted = liveTc.Classify(RuleRow("a.log", old), now, tcScheme) Is Nothing AndAlso
                        liveTc.Classify(RuleRow("a.tmp", old), now, tcScheme) = "tc:#445566"
        liveTc.UseTcFromModel = False
        Dim tcSwitchOff = liveTc.Classify(RuleRow("a.tmp", old), now, tcScheme) Is Nothing
        Check("look:colour-rules-tc-model-live", tcInit AndAlso tcToggledOff AndAlso tcReordered AndAlso tcDeleted AndAlso tcSwitchOff,
              $"init={tcInit} off={tcToggledOff} reorder={tcReordered} del={tcDeleted} switch={tcSwitchOff}")

        ' ---- idempotent, and the owner's own edits survive a change of the Total Commander rules ----
        read1.Write(tcFile)
        Settle(tcFile)
        Dim read2 = FileColorRules.Read(tcFile)
        Dim dump2 = RuleDump(read2.Model)
        read2.Model.SyncTc(tcFile)
        Dim same = dump2 = RuleDump(read1.Model) AndAlso RuleDump(read2.Model) = dump2 AndAlso read2.Model.Entries.Count = list1.Count
        Dim mine As New ColourRuleEntry() With {.Name = "Mine", .Slot = "kind.picture", .Origin = ColourRuleEntry.OriginUser}
        mine.Conditions.Add(New MaskCondition("*.raw", ""))
        read2.Model.Add(mine)
        read2.SetOn("kind.video", False)
        read2.Write(tcFile)
        Dim changed As New JsonArray()
        changed.Add(New JsonObject() From {{"search", "logs"}, {"color", "#112233"}, {"masks", "*.log"}, {"flags", ""}})
        changed.Add(New JsonObject() From {{"search", "iso"}, {"color", "#778899"}, {"masks", "*.iso"}, {"flags", ""}})
        tcFile.SetNode(TcTakeover.RulesSetting, changed)
        Settle(tcFile)
        Dim changedText = tcFile.GetNode(TcTakeover.RulesSetting).ToJsonString()
        Dim read3 = FileColorRules.Read(tcFile)
        Dim list3 = read3.Model.Entries
        Dim ids3 = list3.Select(Function(x) x.Id).ToList()
        Dim survive = list3.Count = FileColorRules.RuleIds.Length + 3 AndAlso ids3.Distinct().Count() = ids3.Count AndAlso
                      list3(0).Slot = "tc:#112233" AndAlso list3(1).Slot = "tc:#778899" AndAlso list3.Where(Function(x) x.Origin = ColourRuleEntry.OriginTc).Count() = 2 AndAlso
                      read3.Model.Find(mine.Id) IsNot Nothing AndAlso Not read3.IsOn("kind.video") AndAlso Not read3.IsOn("kind.audio") AndAlso
                      String.Join(",", list3.Where(Function(x) x.Origin = ColourRuleEntry.OriginDefault).Select(Function(x) x.Id)) = String.Join(",", FileColorRules.RuleIds) AndAlso
                      tcFile.GetNode(TcTakeover.RulesSetting).ToJsonString() = changedText
        tcFile.SetNode(TcTakeover.RulesSetting, New JsonArray())
        Settle(tcFile)
        Dim read4 = FileColorRules.Read(tcFile)
        Dim cleared = Not read4.Model.Entries.Any(Function(x) x.Origin = ColourRuleEntry.OriginTc) AndAlso read4.Model.Entries.Count = FileColorRules.RuleIds.Length + 1
        Check("look:colour-rules-migrate-idempotent", stable AndAlso same AndAlso survive AndAlso cleared,
              $"stable={stable} same={same} survive={survive} cleared={cleared}")
    End Sub

    ' The open predicate point (FILEDO P03 adds column-value conditions without a matcher edit), and a stored
    ' condition nobody registered: kept as it is, never matching, written back unchanged.
    Private Sub CheckRulePredicatePoint(scratch As String)
        Dim now = RulesNow()
        Dim old = now.AddDays(-30)
        ColourConditions.Register(MinSizeCondition.KindName, Function(o) New MinSizeCondition(CLng(ColourConditions.Num(o, "bytes"))))
        Dim stored = New JsonObject() From {{"kind", MinSizeCondition.KindName}, {"bytes", 1000L}}
        Dim made = ColourConditions.FromJson(AsRead(stored))
        Dim big As New PanelItem("big.log", 5000, old, False)
        Dim small As New PanelItem("small.log", 10, old, False)
        Dim e As New RuleExpect(now)
        e.Holds("registered, big", made, big, True)
        e.Holds("registered, small", made, small, False)
        Dim built = TypeOf made Is MinSizeCondition AndAlso made.ToJson().ToJsonString() = stored.ToJsonString()

        Dim unknownJson = New JsonObject() From {{"kind", "selftest.unregistered"}, {"level", 7}}
        Dim unknown = ColourConditions.FromJson(unknownJson)
        e.Holds("unknown, big", unknown, big, False)
        e.Holds("unknown, small", unknown, small, False)
        Dim kept = unknown.Kind = "selftest.unregistered" AndAlso Not TypeOf unknown Is MinSizeCondition AndAlso
                   unknown.ToJson().ToJsonString() = unknownJson.ToJsonString()

        Dim list = ColourRuleList.Defaults()
        Dim own As New ColourRuleEntry() With {.Id = "user.sizeprobe", .Name = "Big logs", .Slot = "user.sizeprobe", .Origin = ColourRuleEntry.OriginUser}
        own.Conditions.Add(New MaskCondition("*.log", ""))
        own.Conditions.Add(made)
        list.Entries.Insert(0, own)
        Dim ghost As New ColourRuleEntry() With {.Id = "user.ghost", .Name = "Ghost", .Slot = "user.ghost", .Origin = ColourRuleEntry.OriginUser}
        ghost.Conditions.Add(unknown)
        list.Entries.Add(ghost)
        Dim sh = New SettingsStore(Path.Combine(scratch, "colour-rules-predicate"), "SELFTEST-PC").SharedPart
        list.Write(sh)
        Settle(sh)
        Dim back = ColourRuleList.Read(sh)
        Dim scheme = RulesScheme("user.sizeprobe", "user.ghost")
        Dim stays = back IsNot Nothing AndAlso RuleDump(back) = RuleDump(list) AndAlso
                    back.Find("user.sizeprobe").Conditions.Count = 2 AndAlso TypeOf back.Find("user.sizeprobe").Conditions(1) Is MinSizeCondition AndAlso
                    back.Classify(big, now, scheme, False) = "user.sizeprobe" AndAlso back.Classify(small, now, scheme, False) Is Nothing AndAlso
                    Not back.Find("user.ghost").Matches(big, now)
        back.Write(sh)
        Settle(sh)
        Dim againOk = RuleDump(ColourRuleList.Read(sh)) = RuleDump(list) AndAlso sh.GetNode(ColourRuleList.Setting).ToJsonString().Contains("selftest.unregistered")
        Check("look:colour-rules-predicate-point", e.Failed.Count = 0 AndAlso built, e.Report() & " built=" & built)
        Check("look:colour-rules-unknown-condition", kept AndAlso stays AndAlso againOk, $"kept={kept} stays={stays} again={againOk}")
    End Sub

    ' Check C of MEDIA-CLASSIFICATION section 4: the tables of rule 1 (amendments included), written out
    ' again here, against the classifier; then rules 3 and 5.
    Private Sub CheckMediaTables()
        Dim tables = New(Category As MediaCategory, Rule As String, Extensions As String)() {
            (MediaCategory.Image, "kind.picture", "jpg jpeg png webp gif bmp avif heic heif svg tiff ico wmf emf jxl tif"),
            (MediaCategory.Video, "kind.video", "mp4 mkv mov webm 3gp flv wmv m4v avi mpg mpeg ts m2ts vob ogv divx m2v mts 3g2 asf"),
            (MediaCategory.Audio, "kind.audio", "mp3 m4a flac aac ogg wma opus amr awb ac3 ec3 ac4 adts thd mka oga caf alac mia mid midi wav wave m4b"),
            (MediaCategory.Book, "kind.book", "epub pdf cbz cbr fb2 mobi cb7 cbt azw3"),
            (MediaCategory.Stream, "kind.stream", "m3u m3u8 pls xspf fmsbcast"),
            (MediaCategory.Container, "kind.archive", "fd-sec zip rar 7z tar gz bz2 xz cab arj lzh iso dmg img vhd vdi qcow2 vmdk"),
            (MediaCategory.Document, "kind.document", "doc docx rtf odt xls xlsx ods ppt pptx odp txt md json xml csv tsv yaml yml toml ini conf html htm")}
        For Each table In tables
            Dim expected = table.Extensions.Split(" "c)
            Dim wrong = expected.Where(Function(e) Not (FileColorRules.CategoryOf("a." & e).Equals(CType(table.Category, MediaCategory?)) AndAlso
                                                       FileColorRules.CategoryOf("A.B." & e.ToUpperInvariant()).Equals(CType(table.Category, MediaCategory?)))).ToList()
            Dim own = FileColorRules.ExtensionsOf(table.Rule).Split(" "c)
            Check("look:media-table-" & table.Category.ToString().ToLowerInvariant(),
                  wrong.Count = 0 AndAlso own.Length = expected.Length AndAlso Not own.Except(expected).Any(), String.Join(" ", wrong))
        Next
        Dim names = New(Name As String, Category As MediaCategory?)() {
            ("film.mkv.download", MediaCategory.Video), ("photo.jpg.temp_copy", MediaCategory.Image),
            ("song.mp3. ", MediaCategory.Audio), ("setup.exe", MediaCategory.Unknown), ("README", MediaCategory.Unknown),
            (".hidden.jpg", Nothing), ("a.tmp", Nothing), ("a.~lock", Nothing), ("a.swp", Nothing),
            ("thumbs.db", Nothing), ("Desktop.ini", Nothing)}
        Dim missed = names.Where(Function(n) Not FileColorRules.CategoryOf(n.Name).Equals(n.Category)).Select(Function(n) n.Name).ToList()
        Check("look:media-matching-and-junk", missed.Count = 0, String.Join("; ", missed))
    End Sub

    Private Sub CheckFonts()
        Dim offered = SchemeFonts.Offered()
        Check("look:fonts-offered-cover-cyrillic", offered.Count > 0 AndAlso
              offered.All(Function(n) SchemeFonts.HasLatinAndCyrillic(New FontFamily(n))), offered.Count & " families")
        Dim fallback = SystemFonts.MessageFontFamily
        Check("look:font-missing-falls-back", SchemeFonts.Pick(fallback, "No Such Font 0403") Is fallback)
        Dim consolas = SchemeFonts.Pick(fallback, "Consolas")
        Check("look:font-consolas-or-fallback", consolas Is fallback OrElse consolas.Source = "Consolas", consolas.Source)
    End Sub

    Private Sub CheckWindowLook(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "look-window"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim start = w.Look
        Check("look:window-default-follows-windows", start IsNot Nothing AndAlso
              (SystemParameters.HighContrast OrElse start.Id = SchemeLibrary.DefaultSchemeId), If(start?.Id, "none"))
        w.ChooseScheme("norton-commander")
        Dim list = w.LeftView.List
        Dim applied = SystemParameters.HighContrast OrElse
                      (list.Scheme IsNot Nothing AndAlso list.Scheme.Id = "norton-commander" AndAlso
                       w.RightView.List.Scheme Is list.Scheme AndAlso
                       DirectCast(w.CommandLine.Background, SolidColorBrush).Color = list.Scheme.ColorOf("cmdline.surface") AndAlso
                       DirectCast(w.FKeyBar.Background, SolidColorBrush).Color = list.Scheme.ColorOf("keybar.surface"))
        Check("look:switch-applies-at-once", applied, If(list.Scheme?.Id, "none"))
        Check("look:choice-kept", New SettingsStore(store.Folder, "SELFTEST-PC").SharedPart.GetString(SchemeLibrary.SchemeSetting) = "norton-commander")
        Dim marked As New PanelItem("a.txt", 1, DateTime.Now.AddDays(-3), False) With {.Marked = True}
        Check("look:marked-ink-role", SystemParameters.HighContrast OrElse
              (list.InkRole(marked, False) = "mark.text" AndAlso list.InkRole(marked, True) = "mark.cursor"))
        w.ChooseScheme("no-such-scheme")
        Check("look:unknown-choice-ignored", SystemParameters.HighContrast OrElse w.Look.Id = "norton-commander")
        w.Close()

        CheckDarkSchemeChrome(scratch)
        CheckDisabledSwatchFill()
    End Sub

    ' FILEDO-0829: a dark colour scheme under a light Windows theme still paints breadcrumbs and panel/window
    ' chrome with the active scheme's inks and surfaces.
    Private Sub CheckDarkSchemeChrome(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "look-dark-chrome"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store, "light")
        Dim host = w.LeftHost
        host.State.NewTab(scratch)
        host.State.NewTab(scratch)
        host.View.Folder = scratch
        Dim pins As New PinnedFolders()
        pins.Toggle(scratch)
        host.ShowPins(pins)
        host.SetDrives(New List(Of DriveEntry) From {
            New DriveEntry("C:\", DriveType.Fixed) With {.Ready = True},
            New DriveEntry("D:\", DriveType.Fixed) With {.Ready = True}
        })
        w.ChooseScheme("total-commander-dark")
        If Not SystemParameters.HighContrast Then
            Dim s = w.Look
            Dim crumbColor = s.EffectiveColor(If(host.IsActivePanel, "title.active.text", "title.inactive.text"), "header.text")
            Dim crumbsOk = host.PathCrumbs.Children.OfType(Of Button)().Any() AndAlso
                           host.PathCrumbs.Children.OfType(Of Button)().All(Function(b) DirectCast(b.Foreground, SolidColorBrush).Color = crumbColor) AndAlso
                           host.PathCrumbs.Children.OfType(Of TextBlock)().All(Function(t) DirectCast(t.Foreground, SolidColorBrush).Color = crumbColor)
            Dim driveButtons = host.DriveButtons.Children.OfType(Of Button)().ToList()
            Dim drivesOk = driveButtons.Count >= 2 AndAlso
                           driveButtons.All(Function(b)
                                                Dim c = DirectCast(b.Background, SolidColorBrush).Color
                                                Return c = s.ColorOf("cursor.bar") OrElse c = s.ColorOf("keybar.surface")
                                            End Function)
            Dim tabs = host.TabStrip.Children.OfType(Of Button)().ToList()
            Dim tabsOk = tabs.Count >= 2 AndAlso
                         tabs.All(Function(b)
                                      Dim c = DirectCast(b.Background, SolidColorBrush).Color
                                      Return c = s.ColorOf("cursor.bar") OrElse c = s.ColorOf("keybar.surface")
                                  End Function)
            Dim pinsOk = DirectCast(host.PinStrip.Background, SolidColorBrush).Color = s.ColorOf("surface") AndAlso
                         host.PinStrip.Children.OfType(Of Button)().Any() AndAlso
                         host.PinStrip.Children.OfType(Of Button)().All(Function(b) DirectCast(b.Background, SolidColorBrush).Color = s.ColorOf("keybar.surface"))
            Dim chromeButtonsOk = DirectCast(host.AddTabButton.Background, SolidColorBrush).Color = s.ColorOf("keybar.surface") AndAlso
                                  DirectCast(host.HistoryButton.Background, SolidColorBrush).Color = s.ColorOf("keybar.surface") AndAlso
                                  DirectCast(host.HotlistButton.Background, SolidColorBrush).Color = s.ColorOf("keybar.surface") AndAlso
                                  DirectCast(w.CommandHelpButton.Background, SolidColorBrush).Color = s.ColorOf("keybar.surface") AndAlso
                                  DirectCast(DirectCast(w.LabHelpCard, Border).Background, SolidColorBrush).Color = s.ColorOf("header.surface")
            Check("look:dark-scheme-chrome", crumbsOk AndAlso drivesOk AndAlso tabsOk AndAlso pinsOk AndAlso chromeButtonsOk,
                  $"crumbs={crumbsOk} drives={drivesOk} tabs={tabsOk} pins={pinsOk} chrome={chromeButtonsOk}")
        Else
            Check("look:dark-scheme-chrome", True, "high-contrast")
        End If
        w.Close()
    End Sub

    ' FILEDO-0829: disabled ColorBox rows still preserve the exact hex colour in their inner swatch fill.
    Private Sub CheckDisabledSwatchFill()
        Dim darkBox As New ColorBox("surface", "#202020", Sub(v)
                                                          End Sub) With {.IsEnabled = False}
        Dim lightBox As New ColorBox("folder", "#FFFFFF", Sub(v)
                                                          End Sub) With {.IsEnabled = False}
        Dim emptyBox As New ColorBox("optional", "", Sub(v)
                                                     End Sub) With {.IsEnabled = False}
        Dim darkOk = TypeOf darkBox.SwatchFill Is SolidColorBrush AndAlso DirectCast(darkBox.SwatchFill, SolidColorBrush).Color = Color.FromRgb(&H20, &H20, &H20)
        Dim lightOk = TypeOf lightBox.SwatchFill Is SolidColorBrush AndAlso DirectCast(lightBox.SwatchFill, SolidColorBrush).Color = Colors.White
        Dim emptyOk = ReferenceEquals(emptyBox.SwatchFill, Brushes.Transparent)
        Check("look:disabled-swatch-fill", darkOk AndAlso lightOk AndAlso emptyOk,
              $"dark={darkOk} light={lightOk} empty={emptyOk}")
    End Sub

End Module
