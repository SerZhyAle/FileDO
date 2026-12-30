Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation

' The self-test rows of FILEDO-0471 and FILEDO-0980 (run from SelfTest.Run): the first start is due on an empty settings
' folder only, every Later writes nothing and without Total Commander the look stays Follow Windows,
' the Total Commander look comes first when it is found, each answer takes effect, the screen builds in
' the five languages and General opens it again. The screen is built, never shown.
Friend Module SelfTestFirstStart

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private ReadOnly TcLines As String() = {
        "[Configuration]", "DarkMode=0",
        "[Colors]", "BackColor=16777215", "ForeColor=0"}

    Friend Sub Run(scratch As String)
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        SharedPrefs.ValuesForTest(SharedPrefs.ThemeValueName) = "light"
        CheckOnce(scratch)
        CheckLater(scratch)
        CheckAnswers(scratch)
        CheckCorners(scratch)
    End Sub

    Private Function Targets(items As List(Of BarItem)) As String
        Return String.Join(",", items.Select(Function(i) i.Run.Target))
    End Function

    Private Sub CheckCorners(scratch As String)
        Dim basic = StarterBars.Corners("basic", False, False, False)
        Dim full = StarterBars.Corners("full", True, True, True)
        Check("first-start:corners-basic-without-cyrflip", basic.Mark(CornerSet.HistoryMark) Is Nothing AndAlso
              basic.Language() IsNot Nothing AndAlso basic.Left.Count = 3 AndAlso basic.Right.Count = 3,
              Targets(basic.Left) & " | " & Targets(basic.Right))
        Check("first-start:corners-full-with-cyrflip", full.Mark(CornerSet.HistoryMark) IsNot Nothing AndAlso
              full.Mark(CornerSet.AvailabilityMark) IsNot Nothing AndAlso full.Left.Count = 7 AndAlso
              full.Right.Count = 8 AndAlso full.Right.Last().Run.Target = CornerSet.NotesId,
              Targets(full.Left) & " | " & Targets(full.Right))

        Dim store As New SettingsStore(Path.Combine(scratch, "first-corners"), "SELFTEST-PC")
        Dim owner As New CommanderWindow(store)
        Dim firstScreen As New FirstStartScreen(owner, Nothing, firstStart:=True)
        Dim screen As New FirstStartScreen(owner, Nothing, firstStart:=False)
        Check("first-start:corners-basic-chosen", firstScreen.Choices.Corners = "basic" AndAlso firstScreen.Radio("corners", "basic") Is Nothing AndAlso
              Not FirstStartScreen.ShouldShowOnFirstStart(Nothing))
        Dim pictured = screen.PictureCorners()
        Dim target As SettingsStore = Nothing
        owner.ApplyFirstStart(firstScreen.Choices, Nothing, target)
        Check("first-start:corners-bar-matches-picture", owner.Corners.Count > 0 AndAlso
              Targets(owner.Corners.Left) = Targets(firstScreen.PictureCorners().Left) AndAlso
              Targets(owner.Corners.Right) = Targets(firstScreen.PictureCorners().Right) AndAlso
              pictured.Count = 0)

        owner.Corners.Right.Add(BarItem.Button(ButtonKind.Action, "view.hidden"))
        Dim reopened As New FirstStartScreen(owner, Nothing, firstStart:=False)
        Check("first-start:corners-reopen-keeps", reopened.Choices.Corners Is Nothing AndAlso
              Targets(reopened.PictureCorners().Right) = Targets(owner.Corners.Right))
        owner.TakeCornerSet("full")
        owner.TakeCornerSet("none")
        Check("first-start:corners-own-button-stays", owner.Corners.Count = 1 AndAlso
              Targets(owner.Corners.Right) = "view.hidden", Targets(owner.Corners.Right))
        owner.Close()
    End Sub

    Private Sub CheckOnce(scratch As String)
        Dim folder = Path.Combine(scratch, "first-once")
        Dim first As New SettingsStore(folder, "SELFTEST-PC")
        Check("first-start:due-on-empty-folder", FirstStartScreen.IsDue(first))
        FirstStartScreen.MarkShown(first)
        Check("first-start:not-on-next-start", Not FirstStartScreen.IsDue(New SettingsStore(folder, "SELFTEST-PC")))
        ' An update finds the settings an earlier version left, without the mark.
        Dim older As New SettingsStore(Path.Combine(scratch, "first-update"), "SELFTEST-PC")
        older.PcPart.SetString("probe", "from an earlier version")
        older.PcPart.Save()
        Check("first-start:not-after-update", Not FirstStartScreen.IsDue(older))
    End Sub

    Private Sub CheckLater(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "first-later"), "SELFTEST-PC")
        Dim owner As New CommanderWindow(store)
        FirstStartScreen.MarkShown(store)
        Dim before = File.ReadAllText(store.SharedPart.FilePath)
        Dim screen As New FirstStartScreen(owner, Nothing, firstStart:=False)

        Dim later = {"language", "look", "keys", "take", "place"}.All(
            Function(q) screen.Radio(q, "") IsNot Nothing AndAlso screen.Radio(q, "").IsChecked.GetValueOrDefault())
        Check("first-start:five-questions-with-later", later)
        Check("first-start:no-tc-look-without-tc", Not screen.LookIds.Contains(TcTakeover.SchemeId) AndAlso
                                                  screen.LookIds.FirstOrDefault() = SchemeLibrary.DefaultSchemeId, String.Join(",", screen.LookIds))
        Dim placeHintShown = screen.PlaceHint IsNot Nothing AndAlso Not screen.PlaceHint.IsHitTestVisible AndAlso
                             screen.PlaceHint.Text = CommanderText.T("fs.place.hint", "en") AndAlso
                             screen.PlaceHint.Visibility = Visibility.Visible
        screen.PlaceBox.Text = "D:\FileDO\Settings"
        Dim placeHintHidden = screen.PlaceHint.Visibility = Visibility.Collapsed
        screen.PlaceBox.Text = ""
        Dim placeHintBack = screen.PlaceHint.Visibility = Visibility.Visible
        screen.Radio("place", "").IsChecked = True
        Check("first-start:place-hint", placeHintShown AndAlso placeHintHidden AndAlso placeHintBack,
              $"shown={placeHintShown} hidden={placeHintHidden} back={placeHintBack}")

        Dim target As SettingsStore = Nothing
        ' "All later" applies nothing; the corners are the one answer chosen beforehand.
        screen.Choices.Corners = Nothing
        Dim problem = owner.ApplyFirstStart(screen.Choices, Nothing, target)
        Check("first-start:later-writes-nothing", problem Is Nothing AndAlso target Is Nothing AndAlso
                                                 File.ReadAllText(store.SharedPart.FilePath) = before AndAlso
                                                 SharedPrefs.Language() = "en", problem)
        Check("first-start:later-look-follows-windows", owner.ChosenSchemeId = SchemeLibrary.DefaultSchemeId, owner.ChosenSchemeId)

        Dim relative As New FirstStartChoices With {.SettingsFolder = "some\folder"}
        Check("first-start:relative-folder-refused", owner.ApplyFirstStart(relative, Nothing, target) IsNot Nothing AndAlso
                                                    target Is Nothing AndAlso CommanderPlace.ChosenFolder() Is Nothing)

        Dim titles As New List(Of String)()
        Dim labels As New List(Of String)()
        Dim names As New List(Of String)()
        Dim tcPaths As New List(Of String)()
        Dim placeHints As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = lang
            Dim shown As New FirstStartScreen(owner, Nothing, firstStart:=False)
            If shown.Window.Title = CommanderText.T("fs.title", lang) AndAlso shown.Window.Title <> "fs.title" Then titles.Add(lang)
            Dim notFound = CommanderText.T("fs.takeOver.notFound", lang)
            If notFound.Contains("->") AndAlso notFound.Contains("Total Commander") Then tcPaths.Add(lang)
            Dim placeHint = CommanderText.T("fs.place.hint", lang)
            If Not String.IsNullOrWhiteSpace(placeHint) AndAlso placeHint <> "fs.place.hint" Then placeHints.Add(lang)
            ' The preview's sample texts speak the chosen language, and no other language's.
            Dim texts = PreviewTexts(shown.Preview)
            Dim foreign = SharedPrefs.Languages.Any(Function(other) other <> lang AndAlso
                                                        texts.Contains(CommanderText.T("preview.marked", other)))
            If texts.Contains(CommanderText.T("preview.header", lang)) AndAlso
               texts.Contains(CommanderText.T("preview.folder", lang)) AndAlso
               texts.Contains(CommanderText.T("preview.marked", lang)) AndAlso Not foreign Then labels.Add(lang)
            Dim follow = shown.Radio("look", SchemeLibrary.DefaultSchemeId)
            If follow IsNot Nothing Then
                Dim answer = AutomationProperties.GetName(follow)
                If answer = CommanderText.T("scheme.follow", lang) AndAlso answer <> "scheme.follow" Then names.Add(lang)
            End If
        Next
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        Check("first-start:five-languages", titles.Count = SharedPrefs.Languages.Length, String.Join(",", titles))
        Check("first-start:tc-notfound-full-path", tcPaths.Count = SharedPrefs.Languages.Length, String.Join(",", tcPaths))
        Check("first-start:place-hint-five-languages", placeHints.Count = SharedPrefs.Languages.Length, String.Join(",", placeHints))
        Check("first-start:preview-follows-language", labels.Count = SharedPrefs.Languages.Length, String.Join(",", labels))
        Check("first-start:look-names-follow-language", names.Count = SharedPrefs.Languages.Length, String.Join(",", names))
        Check("first-start:look-name-qualifiers",
              FirstStartScreen.LookName("dos-navigator-light", "DOS Navigator Light", "builtin", "ru") = "DOS Navigator Светлая" AndAlso
              FirstStartScreen.LookName("total-commander-dark", "Total Commander Dark", "builtin", "de") = "Total Commander Dunkel" AndAlso
              FirstStartScreen.LookName("own", "Winter Light", "user", "ru") = "Winter Light",
              FirstStartScreen.LookName("dos-navigator-light", "DOS Navigator Light", "builtin", "ru"))
        ' The preview fills the row instead of a fixed 300px box pinned to the left.
        Dim preview = screen.Preview
        preview.Measure(New Size(728, Double.PositiveInfinity))
        preview.Arrange(New Rect(0, 0, 728, preview.DesiredSize.Height))
        Check("first-start:preview-fills-row", preview.ActualWidth = 728, preview.ActualWidth.ToString())
        owner.Close()
    End Sub

    ' Every text the preview's little panels show.
    Private Function PreviewTexts(preview As SchemePreview) As HashSet(Of String)
        Dim found As New HashSet(Of String)(StringComparer.Ordinal)
        WalkTexts(preview, found)
        Return found
    End Function

    Private Sub WalkTexts(node As DependencyObject, found As HashSet(Of String))
        Dim text = TryCast(node, TextBlock)
        If text IsNot Nothing Then found.Add(text.Text)
        For i = 0 To VisualTreeHelper.GetChildrenCount(node) - 1
            WalkTexts(VisualTreeHelper.GetChild(node, i), found)
        Next
    End Sub

    Private Sub CheckAnswers(scratch As String)
        Dim tcFolderPath = Path.Combine(scratch, "first-tc")
        Directory.CreateDirectory(tcFolderPath)
        File.WriteAllLines(Path.Combine(tcFolderPath, TcFolder.MainFileName), TcLines)
        Dim problem As String = Nothing
        Dim tc = TcReader.Read(Path.Combine(tcFolderPath, TcFolder.MainFileName), ActionRegistry.Create(), problem)

        Dim store As New SettingsStore(Path.Combine(scratch, "first-answers"), "SELFTEST-PC")
        Dim owner As New CommanderWindow(store)
        FirstStartScreen.MarkShown(store)
        Dim screen As New FirstStartScreen(owner, tc, firstStart:=False)
        Dim minimal As New FirstStartScreen(owner, tc, firstStart:=True)
        Check("first-start:minimal-tc-only", FirstStartScreen.ShouldShowOnFirstStart(tc) AndAlso
                                             minimal.Radio("take", "open") IsNot Nothing AndAlso
                                             minimal.Radio("language", "") Is Nothing AndAlso
                                             minimal.Radio("look", "") Is Nothing AndAlso
                                             minimal.Radio("keys", "") Is Nothing AndAlso
                                             minimal.Radio("place", "") Is Nothing AndAlso
                                             minimal.Radio("corners", "basic") Is Nothing AndAlso
                                             minimal.Choices.Corners = "basic")
        Dim savedSchemes = owner.Schemes.Schemes.ToList()
        owner.Schemes.Schemes.Clear()
        Try
            Dim noLooks As New FirstStartScreen(owner, Nothing, firstStart:=False)
            Check("first-start:empty-look-omitted", noLooks.LookIds.Count = 0 AndAlso noLooks.Radio("look", "") Is Nothing AndAlso noLooks.Preview Is Nothing)
        Finally
            owner.Schemes.Schemes.AddRange(savedSchemes)
        End Try
        Check("first-start:tc-look-first", tc IsNot Nothing AndAlso
                                           screen.LookIds.FirstOrDefault() = TcTakeover.SchemeId AndAlso
                                           screen.LookIds.Skip(1).FirstOrDefault() = SchemeLibrary.DefaultSchemeId,
              If(problem, String.Join(",", screen.LookIds)))

        screen.Radio("look", TcTakeover.SchemeId).IsChecked = True
        screen.Radio("keys", "nc").IsChecked = True
        screen.Radio("take", "open").IsChecked = True
        Dim destination = Path.Combine(scratch, "first-moved")
        screen.Choices.SettingsFolder = destination
        screen.Choices.Language = "uk"

        Dim target As SettingsStore = Nothing
        Dim refusal = owner.ApplyFirstStart(screen.Choices, tc, target)
        Check("first-start:answers-taken", refusal Is Nothing AndAlso screen.Choices.TakeOver AndAlso
                                          owner.ChosenSchemeId = TcTakeover.SchemeId AndAlso
                                          owner.Bindings.Scheme = KeyScheme.NortonDos AndAlso SharedPrefs.Language() = "uk", refusal)
        Check("first-start:settings-moved", target IsNot Nothing AndAlso target.Folder = Path.GetFullPath(destination) AndAlso
                                           target.SharedPart.GetString(SchemeLibrary.SchemeSetting) = TcTakeover.SchemeId AndAlso
                                           CommanderPlace.ChosenFolder() = Path.GetFullPath(destination) AndAlso
                                           Not FirstStartScreen.IsDue(target))
        SharedPrefs.ValuesForTest(SharedPrefs.LanguageValueName) = "en"
        File.Delete(CommanderPlace.PointerFile)
        owner.Close()
    End Sub

End Module
