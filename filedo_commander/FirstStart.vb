Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Interop
Imports Sza.UiKit.Glyphs

' The first start (FILEDO-0471): six questions on one screen - language, look, key map, take-over from
' Total Commander, where settings are kept and what the bottom bar's corners hold (FILEDO-0980). The
' first five each have Later; the corners have Basic (chosen on a first start), Full and Nothing. Later writes nothing, so Commander
' goes on with what it already does (without Total Commander the look is Follow Windows). The screen
' comes once, when the settings folder holds nothing yet, so an update never brings it back; the
' General page opens it again.

' The answers; Nothing (or False) means Later.
Friend NotInheritable Class FirstStartChoices
    Public Property Language As String
    Public Property Look As String
    Public Property Keys As String
    Public Property TakeOver As Boolean
    Public Property SettingsFolder As String
    ' "basic", "full" or "none".
    Public Property Corners As String
End Class

Friend NotInheritable Class FirstStartScreen

    Public Const ShownSetting As String = "firstStart.shown"

    ' True on a first start only: neither settings file is there (an update leaves them in place).
    Public Shared Function IsDue(store As SettingsStore) As Boolean
        Return Not File.Exists(store.SharedPart.FilePath) AndAlso Not File.Exists(store.PcPart.FilePath)
    End Function

    ' Written when the screen is shown, not when it is answered: it never comes twice.
    Public Shared Sub MarkShown(store As SettingsStore)
        Try
            store.SharedPart.SetFlag(ShownSetting, True)
            store.SharedPart.Save()
        Catch
            ' A settings folder that cannot be written asks again next time.
        End Try
    End Sub

    ' Total Commander's settings (read-only), or Nothing when it is not found or cannot be read.
    Public Shared Function ReadTc(store As SettingsStore) As TcSettings
        Try
            Dim main = SettingsPageAdvanced.TcMainFile(store)
            If main Is Nothing Then Return Nothing
            Dim problem As String = Nothing
            Return TcReader.Read(main, ActionRegistry.Create(), problem)
        Catch
            Return Nothing
        End Try
    End Function

    Public ReadOnly Property Choices As New FirstStartChoices()
    Public ReadOnly Property Window As Window
    ' The store the window must be rebuilt over after closing, or Nothing to keep the window.
    Public Property ReplaceWith As SettingsStore

    Private ReadOnly _owner As CommanderWindow
    Private ReadOnly _tc As TcSettings
    Private ReadOnly _firstStart As Boolean
    Private ReadOnly _helpGlyph As Geometry
    Private ReadOnly _radios As New Dictionary(Of String, RadioButton)(StringComparer.Ordinal)
    Private ReadOnly _looks As New List(Of Tuple(Of String, String, PanelScheme))()
    Private _preview As SchemePreview
    Private _problem As TextBlock
    Private _placeBox As TextBox
    Private _placeHint As TextBlock
    Private _cornerPicture As Border

    ' True when the first-start screen actually has something to ask (Total Commander was found).
    Public Shared Function ShouldShowOnFirstStart(tc As TcSettings) As Boolean
        Return tc IsNot Nothing
    End Function

    ' firstStart False (opened again from Settings): no set is chosen, so the corners stay as they are.
    Public Sub New(owner As CommanderWindow, tc As TcSettings, Optional firstStart As Boolean = True)
        _owner = owner
        _tc = tc
        _firstStart = firstStart
        If firstStart Then Choices.Corners = "basic"
        Using host As New CommanderKitHost(owner.Store)
            _helpGlyph = New GlyphCatalog(host).Find("app.help")
        End Using
        CollectLooks()
        Window = RunDialogParts.MakeWindow("", AddressOf owner.Role)
        Window.SizeToContent = SizeToContent.Height
        Window.Width = 760
        Window.MaxHeight = SystemParameters.WorkArea.Height * 0.95
        Window.FontFamily = owner.FontFamily
        AddHandler Window.SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Window).Handle, owner.IsDark)
        AddHandler Window.PreviewKeyDown, AddressOf OnHelpKey
        Render()
    End Sub

    Private Sub OnHelpKey(sender As Object, e As KeyEventArgs)
        If e.Key <> Key.F1 OrElse Keyboard.Modifiers <> ModifierKeys.None Then Return
        e.Handled = True
        If Not e.IsRepeat Then
            CommanderHelp.OpenPage(Window, CommanderHelpContent.FirstStart, Lang,
                                   Help.ElementOf(TryCast(e.OriginalSource, DependencyObject)))
        End If
    End Sub

    Private ReadOnly Property Lang As String
        Get
            Return If(Choices.Language, SharedPrefs.Language())
        End Get
    End Property

    Private Function T(key As String) As String
        Return CommanderText.T(key, Lang)
    End Function

    ' The looks offered: the owner's Total Commander look first when it is found, then the active
    ' default (Follow Windows on first start), then every remaining scheme.
    Private Sub CollectLooks()
        Dim library = If(_owner.Schemes, SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(_owner.Store)))
        Dim mine As PanelScheme = Nothing
        If _tc IsNot Nothing Then
            mine = library.Find(TcTakeover.SchemeId)
            If mine Is Nothing Then
                Dim problem As String = Nothing
                Dim json = TcTakeover.BuildSchemeJson(_tc, problem)
                If json IsNot Nothing Then mine = PanelScheme.Parse(json, TcTakeover.SchemeId, "user", problem)
            End If
        End If
        Dim added As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If mine IsNot Nothing AndAlso added.Add(TcTakeover.SchemeId) Then
            _looks.Add(Tuple.Create(TcTakeover.SchemeId, TcTakeover.SchemeName, mine))
        End If
        Dim activeId = If(String.IsNullOrEmpty(_owner.ChosenSchemeId), SchemeLibrary.DefaultSchemeId, _owner.ChosenSchemeId)
        Dim active = library.Find(activeId)
        If active IsNot Nothing AndAlso added.Add(active.Id) Then
            _looks.Add(Tuple.Create(active.Id, active.Name, active))
        End If
        Dim follow = library.Find(SchemeLibrary.DefaultSchemeId)
        If follow IsNot Nothing AndAlso added.Add(follow.Id) Then
            _looks.Add(Tuple.Create(follow.Id, follow.Name, follow))
        End If
        For Each s In library.Schemes
            If Not added.Add(s.Id) Then Continue For
            _looks.Add(Tuple.Create(s.Id, s.Name, s))
        Next
    End Sub

    ' The name a look shows in a language: Follow Windows, the Total Commander takeover look and the
    ' light/dark qualifiers of the shipped schemes speak the language; product names and the user's own
    ' scheme names stay as written.
    Friend Shared Function LookName(id As String, name As String, origin As String, language As String) As String
        If String.Equals(id, SchemeLibrary.DefaultSchemeId, StringComparison.OrdinalIgnoreCase) Then Return CommanderText.T("scheme.follow", language)
        If String.Equals(id, TcTakeover.SchemeId, StringComparison.OrdinalIgnoreCase) Then Return CommanderText.T("scheme.tc", language)
        If origin = "builtin" Then
            If name IsNot Nothing AndAlso name.EndsWith(" Light", StringComparison.Ordinal) Then
                Return name.Substring(0, name.Length - " Light".Length).TrimEnd() & " " & CommanderText.T("scheme.light", language)
            End If
            If name IsNot Nothing AndAlso name.EndsWith(" Dark", StringComparison.Ordinal) Then
                Return name.Substring(0, name.Length - " Dark".Length).TrimEnd() & " " & CommanderText.T("scheme.dark", language)
            End If
        End If
        Return name
    End Function

    Friend ReadOnly Property LookIds As List(Of String)
        Get
            Return _looks.Select(Function(l) l.Item1).ToList()
        End Get
    End Property

    ' The radio button of an answer ("" = Later), or Nothing.
    Friend Function Radio(question As String, value As String) As RadioButton
        Dim found As RadioButton = Nothing
        Return If(_radios.TryGetValue(question & "|" & value, found), found, Nothing)
    End Function

    ' The preview the screen shows now; the self-test reads its sample texts and its width.
    Friend ReadOnly Property Preview As SchemePreview
        Get
            Return _preview
        End Get
    End Property

    Friend ReadOnly Property PlaceBox As TextBox
        Get
            Return _placeBox
        End Get
    End Property

    Friend ReadOnly Property PlaceHint As TextBlock
        Get
            Return _placeHint
        End Get
    End Property

    ' Builds the whole screen in the chosen language; choosing a language rebuilds it at once.
    Private Sub Render()
        _radios.Clear()
        _preview = Nothing
        _placeBox = Nothing
        _placeHint = Nothing
        _cornerPicture = Nothing
        Window.Title = T("fs.title")
        Window.Language = Markup.XmlLanguage.GetLanguage(Lang)

        Dim stack As New StackPanel() With {.Margin = New Thickness(16)}
        Dim heading As New DockPanel()
        Dim helpButton = CommanderHelp.HelpButton(Window, CommanderHelpContent.FirstStart, Lang, AddressOf _owner.Role)
        If _helpGlyph IsNot Nothing Then
            helpButton.Content = New System.Windows.Shapes.Path With {
                .Data = _helpGlyph, .Fill = helpButton.Foreground, .Stretch = Stretch.Uniform,
                .Width = 16, .Height = 16}
        End If
        DockPanel.SetDock(helpButton, Dock.Right)
        heading.Children.Add(helpButton)
        heading.Children.Add(Note(T("fs.intro")))
        stack.Children.Add(heading)

        If Not _firstStart Then
            Dim languages = Question(stack, "language", T("grp.general.language"))
            Add(languages, "language", "", T("fs.later"), Choices.Language Is Nothing, Sub() SetLanguage(Nothing))
            For i = 0 To SharedPrefs.Languages.Length - 1
                Dim code = SharedPrefs.Languages(i)
                Add(languages, "language", code, SettingsPageGeneral.LanguageNames(i), Choices.Language = code, Sub() SetLanguage(code))
            Next

            If _looks.Count > 0 Then
                Dim looks = Question(stack, "look", T("sec.look"))
                Add(looks, "look", "", T("fs.later"), Choices.Look Is Nothing, Sub() SetLook(Nothing))
                For Each look In _looks
                    Dim id = look.Item1
                    Dim shown = SchemeLibrary.Effective(look.Item3, _owner.IsDark, SystemParameters.HighContrast)
                    Dim shownName = LookName(id, look.Item2, look.Item3.Origin, Lang)
                    Dim button = Add(looks, "look", id, SchemeChooser.Strip(shown, shownName), Choices.Look = id, Sub() SetLook(id))
                    AutomationProperties.SetName(button, shownName)
                Next
                _preview = New SchemePreview() With {.Width = Double.NaN, .HorizontalAlignment = HorizontalAlignment.Stretch,
                                                     .Margin = New Thickness(0, 4, 0, 0), .SampleLanguage = Lang}
                AutomationProperties.SetName(_preview, T("look.preview"))
                stack.Children.Add(_preview)
                ShowPreview()
            End If

            Dim keys = Question(stack, "keys", T("row.keymap"))
            Add(keys, "keys", "", T("fs.later"), Choices.Keys Is Nothing, Sub() Choices.Keys = Nothing)
            Add(keys, "keys", "tc", ActionTexts.ActionName("scheme.tc", Lang), Choices.Keys = "tc", Sub() Choices.Keys = "tc")
            Add(keys, "keys", "nc", ActionTexts.ActionName("scheme.nc", Lang), Choices.Keys = "nc", Sub() Choices.Keys = "nc")
        End If

        If Not _firstStart OrElse _tc IsNot Nothing Then
            Dim take = Question(stack, "take", T("row.general.takeOver"))
            stack.Children.Insert(stack.Children.IndexOf(take), Note(T(If(_tc Is Nothing, "fs.takeOver.notFound", "fs.takeOver.found"))))
            Add(take, "take", "", T("fs.later"), Not Choices.TakeOver, Sub() Choices.TakeOver = False)
            Dim openTake = Add(take, "take", "open", T("fs.takeOver.open"), Choices.TakeOver, Sub() Choices.TakeOver = True)
            If _tc Is Nothing Then openTake.IsEnabled = False
        End If

        If Not _firstStart Then
            Dim place = Question(stack, "place", T("fs.place"))
            stack.Children.Insert(stack.Children.IndexOf(place), Note(String.Format(T("fs.place.now"), _owner.Store.Folder)))
            BuildPlace(place)

            Dim corners = Question(stack, "corners", CommanderText.T("corner.title", Lang))
            For Each entry In {"basic", "full", "none"}
                Dim kind = entry
                Add(corners, "corners", kind, CommanderText.T("corner.set." & kind, Lang), Choices.Corners = kind,
                    Sub()
                        Choices.Corners = kind
                        ShowCorners()
                    End Sub)
            Next
            _cornerPicture = New Border() With {.BorderThickness = New Thickness(1), .BorderBrush = _owner.Role("Border"),
                                                .Background = _owner.Role("SurfaceRaised"), .Padding = New Thickness(2)}
            AutomationProperties.SetName(_cornerPicture, CommanderText.T("corner.set.picture", Lang))
            stack.Children.Add(_cornerPicture)
            stack.Children.Add(Note(CommanderText.T("corner.set.faded", Lang)))
            ShowCorners()
        End If

        _problem = Note("")
        _problem.Visibility = Visibility.Collapsed
        AutomationProperties.SetLiveSetting(_problem, AutomationLiveSetting.Assertive)
        stack.Children.Add(_problem)

        Dim done = RunDialogParts.MakeButton(T("fs.done"), AddressOf _owner.Role)
        done.IsDefault = True
        AddHandler done.Click, Sub() Accept()
        Dim later = RunDialogParts.MakeButton(T("fs.allLater"), AddressOf _owner.Role)
        later.IsCancel = True
        stack.Children.Add(RunDialogParts.ButtonRow(done, later))

        Window.Content = New ScrollViewer() With {.Content = stack, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto}
    End Sub

    Private Sub BuildPlace(place As Panel)
        Dim box As New TextBox() With {.Text = If(Choices.SettingsFolder, ""), .Width = 360,
                                       .Background = _owner.Role("SurfaceSunken"), .Foreground = _owner.Role("TextPrimary"),
                                       .BorderBrush = _owner.Role("Border")}
        AutomationProperties.SetName(box, T("fs.place.folder"))
        Dim hint As New TextBlock() With {
            .Text = T("fs.place.hint"),
            .IsHitTestVisible = False,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(6, 0, 6, 0),
            .Foreground = _owner.Role("TextMuted"),
            .Visibility = If(String.IsNullOrEmpty(box.Text), Visibility.Visible, Visibility.Collapsed)
        }
        Dim boxHost As New Grid() With {.Margin = New Thickness(0, 0, 6, 0)}
        boxHost.Children.Add(box)
        boxHost.Children.Add(hint)
        _placeBox = box
        _placeHint = hint
        Dim later = Add(place, "place", "", T("fs.later"), Choices.SettingsFolder Is Nothing,
                        Sub() Choices.SettingsFolder = Nothing)
        Dim folder = Add(place, "place", "folder", T("fs.place.folder"), Choices.SettingsFolder IsNot Nothing,
                         Sub() Choices.SettingsFolder = box.Text.Trim())
        AddHandler box.TextChanged, Sub()
                                        hint.Visibility = If(String.IsNullOrEmpty(box.Text), Visibility.Visible, Visibility.Collapsed)
                                        Choices.SettingsFolder = box.Text.Trim()
                                        folder.IsChecked = True
                                    End Sub
        Dim browse = RunDialogParts.MakeButton(T("fs.browse"), AddressOf _owner.Role)
        AddHandler browse.Click, Sub()
                                     Dim dialog As New Microsoft.Win32.OpenFolderDialog()
                                     If dialog.ShowDialog(Window) = True Then box.Text = dialog.FolderName
                                 End Sub
        place.Children.Add(boxHost)
        place.Children.Add(browse)
    End Sub

    Private Shared Function Note(text As String) As TextBlock
        Return New TextBlock() With {.Text = text, .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 0, 0, 4)}
    End Function

    ' A caption and the row its answers go into.
    Private Function Question(stack As StackPanel, id As String, caption As String) As WrapPanel
        stack.Children.Add(New TextBlock() With {.Text = caption, .FontWeight = FontWeights.Bold, .Margin = New Thickness(0, 10, 0, 4)})
        Dim row As New WrapPanel()
        AutomationProperties.SetName(row, caption)
        AutomationProperties.SetAutomationId(row, "help:" & id)
        stack.Children.Add(row)
        Return row
    End Function

    Private Function Add(row As Panel, question As String, value As String, content As Object, chosen As Boolean, take As Action) As RadioButton
        Dim button As New RadioButton() With {.Content = content, .GroupName = question, .IsChecked = chosen,
                                              .Foreground = _owner.Role("TextPrimary"), .Margin = New Thickness(0, 0, 14, 4),
                                              .VerticalContentAlignment = VerticalAlignment.Center}
        AddHandler button.Checked, Sub() take()
        row.Children.Add(button)
        _radios(question & "|" & value) = button
        Return button
    End Function

    Private Sub SetLanguage(code As String)
        If Choices.Language = code Then Return
        Choices.Language = code
        ' After the click has finished: the clicked button is rebuilt with the rest.
        Window.Dispatcher.BeginInvoke(Sub()
                                          Render()
                                          Radio("language", If(code, ""))?.Focus()
                                      End Sub)
    End Sub

    Private Sub SetLook(id As String)
        Choices.Look = id
        ShowPreview()
    End Sub

    ' The preview shows the picked look, or the one in force while the answer is Later.
    Private Sub ShowPreview()
        If _preview Is Nothing Then Return
        Dim id = If(Choices.Look, _owner.ChosenSchemeId)
        Dim look = _looks.FirstOrDefault(Function(l) String.Equals(l.Item1, id, StringComparison.OrdinalIgnoreCase))
        _preview.Show(If(look Is Nothing, Nothing, SchemeLibrary.Effective(look.Item3, _owner.IsDark, SystemParameters.HighContrast)))
    End Sub

    ' What the picture shows.
    Friend Function PictureCorners() As CornerSet
        Return _owner.CornersWithSet(Choices.Corners)
    End Function

    ' The small picture of the bar; drawn again when the answer changes or the programs are found.
    Friend Sub ShowCorners()
        If _cornerPicture Is Nothing Then Return
        Dim shown = PictureCorners()
        Dim bar As New DockPanel() With {.LastChildFill = True}
        For Each side In {(Items:=shown.Left, Edge:=Dock.Left), (Items:=shown.Right, Edge:=Dock.Right)}
            Dim panel As New WrapPanel() With {.MaxWidth = 300}
            For Each item In side.Items
                panel.Children.Add(Chip(item))
            Next
            DockPanel.SetDock(panel, side.Edge)
            bar.Children.Add(panel)
        Next
        bar.Children.Add(New TextBlock() With {.Text = "F3  F4  F5  F6  F7  F8", .Foreground = _owner.Role("TextMuted"),
                                               .HorizontalAlignment = HorizontalAlignment.Center,
                                               .VerticalAlignment = VerticalAlignment.Center,
                                               .TextTrimming = TextTrimming.CharacterEllipsis, .Margin = New Thickness(6, 0, 6, 0)})
        _cornerPicture.Child = bar
    End Sub

    Private Function Chip(item As BarItem) As Border
        Dim mark = CornerSet.MarkId(item)
        Dim name As String
        Dim sign As String
        ' Faded: a mark that takes no room until it has something to say.
        Dim faded = False
        If CornerSet.IsLanguage(item) Then
            name = CommanderText.T("corner.language", Lang)
            sign = _owner.CornerLanguage.Invoke().TwoLetterISOLanguageName.ToUpperInvariant()
        ElseIf mark IsNot Nothing Then
            name = CommanderText.T(mark, Lang)
            faded = {CornerSet.DevicesMark, CornerSet.AdminMark, CornerSet.ClipMark, CornerSet.ClockMark,
                     CornerSet.JobsMark, CornerSet.UndoMark, CornerSet.ListMark}.Contains(mark)
            Select Case mark
                Case CornerSet.DevicesMark
                    sign = ChrW(&H21C4).ToString()
                Case CornerSet.AdminMark
                    sign = ChrW(&H26E8).ToString()
                Case CornerSet.NetworkMark
                    sign = ChrW(&H2193) & ChrW(&H2191)
                Case CornerSet.DiskMark
                    sign = "MB/s"
                Case CornerSet.LoadMark
                    sign = "CPU"
                Case CornerSet.AvailabilityMark
                    sign = ChrW(&H25CF).ToString()
                Case CornerSet.ClipMark
                    sign = ChrW(&H29C9).ToString()
                Case CornerSet.HistoryMark
                    sign = ChrW(&H2398).ToString()
                Case CornerSet.LaunchesMark
                    sign = ChrW(&H25B6).ToString()
                Case CornerSet.ClockMark
                    sign = "12:00"
                Case CornerSet.JobsMark
                    sign = "2"
                Case CornerSet.UndoMark
                    sign = ChrW(&H21B6).ToString()
                Case Else
                    sign = ChrW(&H2630).ToString()
            End Select
        Else
            name = item.DisplayName(Lang)
            sign = If(item.Run.Target = CornerSet.NotesId, ChrW(&H270E).ToString(), name)
        End If
        Dim box As New Border() With {
            .BorderThickness = New Thickness(1), .BorderBrush = _owner.Role("Border"), .Background = _owner.Role("Control"),
            .Padding = New Thickness(5, 0, 5, 0), .Margin = New Thickness(1), .Opacity = If(faded, 0.5, 1.0), .ToolTip = name,
            .Child = New TextBlock() With {.Text = sign, .Foreground = _owner.Role("TextPrimary")}}
        AutomationProperties.SetName(box, name)
        Return box
    End Function

    ' Puts the answers in place; the screen stays, with the reason, when the settings cannot move.
    Private Sub Accept()
        Dim target As SettingsStore = Nothing
        Dim problem = _owner.ApplyFirstStart(Choices, _tc, target)
        If problem IsNot Nothing Then
            _problem.Text = problem
            _problem.Visibility = Visibility.Visible
            Return
        End If
        ReplaceWith = target
        Window.DialogResult = True
    End Sub

End Class

Partial Public NotInheritable Class CommanderWindow

    ' Set by Program.Main on a first start; the screen then opens over the drawn window.
    Friend Property FirstStartDue As Boolean

    Friend Sub ShowFirstStart(Optional firstTime As Boolean = False)
        CommanderSettings.CloseForGood()
        FirstStartScreen.MarkShown(_store)
        Dim tc = FirstStartScreen.ReadTc(_store)
        If firstTime AndAlso Not FirstStartScreen.ShouldShowOnFirstStart(tc) Then
            If Corners.Count = 0 Then TakeCornerSet("basic")
            Return
        End If
        Dim screen As New FirstStartScreen(Me, tc, firstTime)
        screen.Window.Owner = Me
        ' The owner's programs are searched for in the background; the picture follows what is found.
        Dim found As EventHandler = Sub(s, e) screen.ShowCorners()
        AddHandler BarsChanged, found
        Dim answered = screen.Window.ShowDialog()
        RemoveHandler BarsChanged, found
        If answered <> True Then Return
        Dim now = Me
        If screen.ReplaceWith IsNot Nothing Then now = ReplaceWindow(screen.ReplaceWith)
        If screen.Choices.TakeOver Then now.OpenSettings("total-commander")
    End Sub

    ' Writes the answers. Nothing on success, else why the settings folder did not move. replaceWith:
    ' the store a new window must show (a language or folder choice), else Nothing.
    Friend Function ApplyFirstStart(choices As FirstStartChoices, tc As TcSettings, ByRef replaceWith As SettingsStore) As String
        replaceWith = Nothing
        If choices.Keys IsNot Nothing Then SetScheme(If(choices.Keys = "nc", KeyScheme.NortonDos, KeyScheme.TotalCommander))
        If choices.Look IsNot Nothing Then
            ' The Total Commander look is written once; an existing (perhaps edited) one is kept.
            If choices.Look = TcTakeover.SchemeId AndAlso tc IsNot Nothing AndAlso _schemes.Find(TcTakeover.SchemeId) Is Nothing Then
                Dim problem = TcTakeover.ApplyLook(_store, tc)
                If problem IsNot Nothing Then Return problem
                _schemes = SchemeLibrary.Load(SchemeLibrary.BuiltinFolder, SchemeLibrary.UserFolder(_store))
            End If
            ChooseScheme(choices.Look)
        End If
        ' Before the move, so the corners go along with the settings.
        If choices.Corners IsNot Nothing Then TakeCornerSet(choices.Corners)
        Dim moved As SettingsStore = Nothing
        If Not String.IsNullOrWhiteSpace(choices.SettingsFolder) Then
            ' A relative path would land wherever the program happens to run from.
            If Not Path.IsPathFullyQualified(choices.SettingsFolder.Trim()) Then Return CommanderText.T("adv.place.bad")
            If IsVisible Then
                SavePlacement()
                SavePanels()
            End If
            Dim problem = CommanderPlace.MoveSettings(_store, choices.SettingsFolder, Nothing)
            If problem IsNot Nothing Then Return problem
            moved = New SettingsStore(Path.GetFullPath(choices.SettingsFolder.Trim()), _store.PcName)
        End If
        If choices.Language IsNot Nothing AndAlso choices.Language <> SharedPrefs.Language() AndAlso
           SharedPrefs.WriteValue(SharedPrefs.LanguageValueName, choices.Language) Then
            replaceWith = _store
        End If
        If moved IsNot Nothing Then replaceWith = moved
        Return Nothing
    End Function

End Class
