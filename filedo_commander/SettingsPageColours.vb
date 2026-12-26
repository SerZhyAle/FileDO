Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports Sza.UiKit.Model

' The Colours page (FILEDO-0466): the scheme list with its two-panel preview, follow Windows light or
' dark (two halves) or one look, "Save as my scheme", "Read a Total Commander colour file", and the
' chosen scheme's colours. A built-in scheme is read-only; a copy of the user's own takes new colours.
Public NotInheritable Class SettingsPageColours

    ' The self-test answers the file question itself (Nothing: the real dialog opens).
    Friend Shared Property PickFileOverride As Func(Of String)
    Friend Shared Property SaveFileOverride As Func(Of String)
    Friend Shared Property ImportFileOverride As Func(Of String)
    Friend Shared Property FarFileOverride As Func(Of String)

    ' The colour rows: the scheme role, in page order.
    Public Shared ReadOnly Roles As String() = {
        "surface", "alternate", "text", "folder", "hidden", "frame", "cursor.bar", "cursor.frame", "cursor.text", "mark.text", "mark.cursor",
        "panel.active", "panel.inactive",
        "title.active.surface", "title.active.text", "title.inactive.surface", "title.inactive.text",
        "tab.active.surface", "tab.active.text", "tab.inactive.surface", "tab.inactive.text",
        "header.surface", "header.text",
        "keybar.surface", "keybar.text", "cmdline.surface", "cmdline.text", "jobs.surface", "jobs.text"
    }

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim schemes As New SettingGroup("colours-schemes", CommanderText.T("grp.colours.scheme")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New CustomValueSetting(Of String)("scheme-list", CommanderText.T("look.schemes")) With {
                    .Description = CommanderText.T("row.colours.list.hint"),
                    .Keywords = SettingsTexts.Words("kw.scheme"),
                    .HelpAnchor = "scheme-list",
                    .Arrangement = CustomRowArrangement.Wide,
                    .Read = Function() context.Window.Invoke().ChosenSchemeId,
                    .Write = Sub(v) Choose(context, v),
                    .DefaultValue = Function() SchemeLibrary.DefaultSchemeId,
                    .Create = Function(slot) Chooser(context, slot)
                },
                New ChoiceSetting("scheme-mode", CommanderText.T("row.colours.mode")) With {
                    .Description = CommanderText.T("row.colours.mode.hint"),
                    .Keywords = SettingsTexts.Words("kw.theme"),
                    .HelpAnchor = "scheme-mode",
                    .Choices = Function() New ChoiceItem() {
                        New ChoiceItem("one", CommanderText.T("colours.mode.one")),
                        New ChoiceItem("two", CommanderText.T("colours.mode.two"))},
                    .Read = Function() If(context.Window.Invoke().TwoSchemes, "two", "one"),
                    .Write = Sub(v) context.Window.Invoke().SetSchemeMode(v = "two"),
                    .DefaultValue = Function() "one"
                },
                HalfRow(context, "scheme-light", "row.colours.light", LookOptions.SchemeLightSetting),
                HalfRow(context, "scheme-dark", "row.colours.dark", LookOptions.SchemeDarkSetting),
                New BoolSetting("classic-dialogs", CommanderText.T("row.colours.classicDialogs")) With {
                    .Description = CommanderText.T("row.colours.classicDialogs.hint"),
                    .Keywords = SettingsTexts.Words("kw.classicDialogs", "kw.scheme"),
                    .HelpAnchor = "classic-dialogs",
                    .Key = LookOptions.ClassicDialogsSetting,
                    .Read = Function() context.Window.Invoke().Options.ClassicDialogs,
                    .Write = Sub(v) context.Window.Invoke().SetLookFlag(LookOptions.ClassicDialogsSetting, v),
                    .DefaultValue = Function() False
                },
                New ActionSetting("save-as", CommanderText.T("row.colours.saveAs")) With {
                    .Description = CommanderText.T("row.colours.saveAs.hint"),
                    .HelpAnchor = "save-as",
                    .Commands = {
                        New KitCommand("save-scheme", CommanderText.T("row.colours.saveAs.btn"),
                                       Function(ctx)
                                           SaveAs(context)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                New ActionSetting("export-scheme", CommanderText.T("row.colours.export")) With {
                    .Description = CommanderText.T("row.colours.export.hint"),
                    .Keywords = SettingsTexts.Words("kw.scheme"),
                    .HelpAnchor = "export-scheme",
                    .Commands = {
                        New KitCommand("export-scheme", CommanderText.T("row.colours.export.btn"),
                                       Function(ctx)
                                           ExportScheme(context)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                New ActionSetting("import-scheme", CommanderText.T("row.colours.import")) With {
                    .Description = CommanderText.T("row.colours.import.hint"),
                    .Keywords = SettingsTexts.Words("kw.scheme"),
                    .HelpAnchor = "import-scheme",
                    .Commands = {
                        New KitCommand("import-scheme", CommanderText.T("row.colours.import.btn"),
                                       Function(ctx)
                                           ImportScheme(context)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                New ActionSetting("read-far-file", CommanderText.T("row.colours.readFar")) With {
                    .Description = CommanderText.T("row.colours.readFar.hint"),
                    .Keywords = SettingsTexts.Words("kw.scheme"),
                    .HelpAnchor = "read-far-file",
                    .Commands = {
                        New KitCommand("read-far-colours", CommanderText.T("row.colours.readFar.btn"),
                                       Function(ctx)
                                           ReadFarFile(context)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                New ActionSetting("read-tc-file", CommanderText.T("row.colours.readTc")) With {
                    .Description = CommanderText.T("row.colours.readTc.hint"),
                    .Keywords = SettingsTexts.Words("kw.tc"),
                    .HelpAnchor = "read-tc-file",
                    .Commands = {
                        New KitCommand("read-tc-colours", CommanderText.T("row.colours.readTc.btn"),
                                       Function(ctx)
                                           ReadTcFile(context)
                                           Return Task.CompletedTask
                                       End Function)
                    }
                },
                New InfoSetting("scheme-note", CommanderText.T("row.colours.note")) With {
                    .HelpAnchor = "scheme-note",
                    .VisibleWhen = Function() Not String.IsNullOrEmpty(context.Window.Invoke().SchemeNote),
                    .Value = Function() If(context.Window.Invoke().SchemeNote, "")
                }
            }
        }

        Dim rows As New List(Of SettingBase) From {
            New InfoSetting("colours-read-only", "") With {
                .HelpAnchor = "colours-read-only",
                .VisibleWhen = Function() Not Editable(context),
                .Tone = Function() Tone.Info,
                .Value = Function() CommanderText.T("colours.readOnly")
            },
            New ChoiceSetting("cursor-style", CommanderText.T("row.colours.cursorStyle")) With {
                .HelpAnchor = "cursor-style",
                .EnabledWhen = Function() Editable(context),
                .Choices = Function() New ChoiceItem() {
                    New ChoiceItem("frame", CommanderText.T("colours.cursor.frame")),
                    New ChoiceItem("bar", CommanderText.T("colours.cursor.bar"))},
                .Read = Function() If(context.Window.Invoke().ChosenShown?.CursorFrame = True, "frame", "bar"),
                .Write = Sub(v) context.Window.Invoke().EditCursorStyle(v = "frame"),
                .DefaultValue = Function() If(BaseScheme(context)?.CursorFrame = True, "frame", "bar")
            }
        }
        For Each role In Roles
            rows.Add(ColourRow(context, role))
        Next
        ' One row per user colour rule (FILEDO-1541), built from the rule list when the page is built; they have no
        ' shipped default, so the generated settings reference does not list them (write-site-settings.ps1 skips this loop).
        For Each userRole In UserRoles(context)
            rows.Add(ColourRow(context, userRole))
        Next
        Dim colours As New SettingGroup("colours-roles", CommanderText.T("grp.colours.roles")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = rows.ToArray()
        }
        Return New SettingsPage With {.Groups = {schemes, colours}, .Subscribe = Function(redraw) New LookWatch(context.Window.Invoke(), redraw)}
    End Function

    Private Shared Function HalfRow(context As SettingsContext, id As String, key As String, setting As String) As SettingBase
        Return New ChoiceSetting(id, CommanderText.T(key)) With {
            .HelpAnchor = id,
            .VisibleWhen = Function() context.Window.Invoke().TwoSchemes,
            .Choices = Function() context.Window.Invoke().Schemes.Schemes.Select(Function(s) New ChoiceItem(s.Id, FirstStartScreen.LookName(s.Id, s.Name, s.Origin, SharedPrefs.Language()))).ToArray(),
            .Read = Function() context.Window.Invoke().HalfSchemeId(setting = LookOptions.SchemeDarkSetting),
            .Write = Sub(v) context.Window.Invoke().SetLookText(setting, v),
            .DefaultValue = Function() SchemeLibrary.DefaultSchemeId
        }
    End Function

    Private Shared Function ColourRow(context As SettingsContext, role As String) As SettingBase
        Dim id = "colour-" & role.Replace("."c, "-"c)
        Return New CustomValueSetting(Of String)(id, CommanderText.T("colour." & role)) With {
            .HelpAnchor = id,
            .Keywords = SettingsTexts.Words("kw.scheme"),
            .Arrangement = CustomRowArrangement.Inline,
            .EnabledWhen = Function() Editable(context),
            .Read = Function() ColourOf(context.Window.Invoke().ChosenShown, role),
            .Write = Sub(v)
                         If Not Editable(context) Then Return
                         Dim w = context.Window.Invoke()
                         If String.IsNullOrEmpty(v) AndAlso (PanelScheme.OptionalRoles.Contains(role) OrElse PanelScheme.IsUserRuleRole(role)) Then
                             w.ClearColor(role)
                             Return
                         End If
                         Dim c As Color
                         If PanelScheme.TryParseColor(v, c) Then w.EditColor(role, c)
                     End Sub,
            .DefaultValue = Function() ColourOf(BaseScheme(context), role),
            .Create = Function(slot)
                          Dim box As New ColorBox(CommanderText.T("colour." & role), slot.Value, Sub(v) slot.Commit(v))
                          Dim updateBox As Action = Sub()
                                                        Dim w = context.Window.Invoke()
                                                        box.ShowValue(ColourOf(w.ChosenShown, role))
                                                        box.IsEnabled = Editable(context)
                                                        box.SetContrast(ContrastOf(w.ChosenShown, role), w.Role("Warning"), w.Role("TextMuted"))
                                                    End Sub
                          updateBox()
                          LookWatch.Follow(box, context.Window.Invoke(), updateBox)
                          Return box
                      End Function
        }
    End Function

    ' The roles of the user-created rules: the slots of the rule list, then any other user role the chosen scheme names.
    Friend Shared Function UserRoles(context As SettingsContext) As List(Of String)
        Dim w = context.Window.Invoke()
        Dim result As New List(Of String)()
        If w.Rules IsNot Nothing Then
            For Each entry In w.Rules.Model.Entries
                If PanelScheme.IsUserRuleRole(entry.Slot) AndAlso Not result.Contains(entry.Slot) Then result.Add(entry.Slot)
            Next
        End If
        If w.ChosenShown IsNot Nothing Then
            For Each role In w.ChosenShown.RuleRoles().Where(AddressOf PanelScheme.IsUserRuleRole)
                If Not result.Contains(role) Then result.Add(role)
            Next
        End If
        Return result
    End Function

    ' The colour a scheme draws a role with; "" for an optional role the scheme does not name.
    Friend Shared Function ColourOf(scheme As PanelScheme, role As String) As String
        Return If(scheme IsNot Nothing AndAlso scheme.Has(role), SchemeEditor.Hex(scheme.ColorOf(role)), "")
    End Function

    ' WCAG contrast info for a text colour row (FILEDO-1526).
    Friend Shared Function ContrastOf(scheme As PanelScheme, role As String) As PanelScheme.RoleContrast
        If scheme Is Nothing Then Return New PanelScheme.RoleContrast(False, 0, PanelScheme.TextFloor)
        Return scheme.ContrastOf(role)
    End Function

    Friend Shared Function Editable(context As SettingsContext) As Boolean
        Return context.Window.Invoke().ChosenScheme?.Origin = "user"
    End Function

    Private Shared Function BaseScheme(context As SettingsContext) As PanelScheme
        Dim w = context.Window.Invoke()
        Dim id = SchemeEditor.BaseOf(w.ChosenScheme)
        Dim found = w.Schemes.Find(id)
        Return If(found Is Nothing, w.ChosenShown, SchemeLibrary.Effective(found, w.IsDark, False))
    End Function

    Private Shared Function Chooser(context As SettingsContext, slot As IValueSlot(Of String)) As FrameworkElement
        Dim list As New SchemeChooser(Function(id) SchemeLibrary.Effective(context.Window.Invoke().Schemes.Find(id), context.Window.Invoke().IsDark, False),
                                         Sub(v) slot.Commit(v))
        Dim fill = Sub()
                       Dim w = context.Window.Invoke()
                       Dim lang = SharedPrefs.Language()
                       list.Fill(w.Schemes.Schemes.Select(Function(s) Tuple.Create(s.Id, FirstStartScreen.LookName(s.Id, s.Name, s.Origin, lang))).ToList(), w.ChosenSchemeId)
                   End Sub
        fill()
        LookWatch.Follow(list, context.Window.Invoke(), fill)
        Return list
    End Function

    Private Shared Sub Choose(context As SettingsContext, id As String)
        If String.Equals(id, context.Window.Invoke().ChosenSchemeId, StringComparison.OrdinalIgnoreCase) Then Return
        context.Window.Invoke().ChooseScheme(id)
    End Sub

    Friend Shared Sub SaveAs(context As SettingsContext)
        context.Window.Invoke().SaveAsMyScheme()
    End Sub

    Friend Shared Sub ExportScheme(context As SettingsContext)
        Dim path As String
        If SaveFileOverride IsNot Nothing Then
            path = SaveFileOverride.Invoke()
        Else
            Dim dialog As New Microsoft.Win32.SaveFileDialog() With {
                .Title = CommanderText.T("row.colours.export"),
                .Filter = "*.json|*.json|*.*|*.*",
                .DefaultExt = ".json",
                .FileName = SchemeEditor.SanitizeSlug(context.Window.Invoke().ChosenSchemeId, "scheme") & ".json"}
            path = If(dialog.ShowDialog(CommanderSettings.Current) = True, dialog.FileName, Nothing)
        End If
        If String.IsNullOrEmpty(path) Then Return
        context.Window.Invoke().ExportCurrentScheme(path)
    End Sub

    Friend Shared Sub ImportScheme(context As SettingsContext)
        Dim path As String
        If ImportFileOverride IsNot Nothing Then
            path = ImportFileOverride.Invoke()
        Else
            Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
                .Title = CommanderText.T("row.colours.import"),
                .Filter = "*.json|*.json|*.*|*.*",
                .CheckFileExists = True}
            path = If(dialog.ShowDialog(CommanderSettings.Current) = True, dialog.FileName, Nothing)
        End If
        If String.IsNullOrEmpty(path) Then Return
        context.Window.Invoke().ImportSchemeFile(path)
    End Sub

    Friend Shared Sub ReadFarFile(context As SettingsContext)
        Dim path As String
        If FarFileOverride IsNot Nothing Then
            path = FarFileOverride.Invoke()
        Else
            Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
                .Title = CommanderText.T("row.colours.readFar"),
                .Filter = "*.farconfig;*.reg|*.farconfig;*.reg|*.*|*.*",
                .CheckFileExists = True}
            path = If(dialog.ShowDialog(CommanderSettings.Current) = True, dialog.FileName, Nothing)
        End If
        If String.IsNullOrEmpty(path) Then Return
        context.Window.Invoke().ReadFarColours(path)
    End Sub

    Friend Shared Sub ReadTcFile(context As SettingsContext)
        Dim path As String
        If PickFileOverride IsNot Nothing Then
            path = PickFileOverride.Invoke()
        Else
            Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
                .Title = CommanderText.T("row.colours.readTc"),
                .Filter = "*.ini;*.inc|*.ini;*.inc|*.*|*.*",
                .CheckFileExists = True}
            path = If(dialog.ShowDialog(CommanderSettings.Current) = True, dialog.FileName, Nothing)
        End If
        If String.IsNullOrEmpty(path) Then Return
        context.Window.Invoke().ReadTcColours(path)
    End Sub

End Class

' A page's rows are read again when a choice changes what other rows show (the scheme, its mode).
' The open Look pages follow the Commander window's look: a choice made anywhere (a page, the scheme
' menu, a new user file) reads the rows again.
Friend NotInheritable Class LookWatch
    Implements IDisposable

    Private ReadOnly _window As CommanderWindow
    Private ReadOnly _redraw As Action

    Public Sub New(window As CommanderWindow, redraw As Action)
        _window = window
        _redraw = redraw
        AddHandler _window.LookChanged, AddressOf OnLook
    End Sub

    Private Sub OnLook(sender As Object, e As EventArgs)
        _window.Dispatcher.BeginInvoke(_redraw)
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        RemoveHandler _window.LookChanged, AddressOf OnLook
    End Sub

    ' A row's own control follows the look while it is on screen.
    Public Shared Sub Follow(control As FrameworkElement, window As CommanderWindow, redraw As Action)
        Dim watch As LookWatch = Nothing
        If CommanderSettings.IsHeadlessMode Then
            watch = New LookWatch(window, redraw)
            Dim onNav As Action = Sub() redraw()
            AddHandler CommanderSettings.HeadlessNavigated, onNav
            AddHandler window.Closed, Sub()
                                          watch?.Dispose()
                                          watch = Nothing
                                          RemoveHandler CommanderSettings.HeadlessNavigated, onNav
                                      End Sub
        End If
        AddHandler control.Loaded, Sub()
                                       watch?.Dispose()
                                       watch = New LookWatch(window, redraw)
                                       redraw()
                                   End Sub
        AddHandler control.Unloaded, Sub()
                                         watch?.Dispose()
                                         watch = Nothing
                                     End Sub
    End Sub
End Class
