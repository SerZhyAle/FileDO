Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows.Automation

' The small windows of the file operations (FILEDO-0404): the F5/F6 destination and the name questions
' (Enter = Start), the one confirmation (its safe answer is the default and has the focus), attributes,
' dates and the list of kept files. Colours come only from the window's palette roles.

' "Questions before acting" (Settings > Operations, FILEDO-0407 shows them): one key per kind of question;
' no value means "ask", so each question starts at "ask"; "no" turns it off.
Public Module Questions
    Public Const DeleteForGood As String = "ask.deleteForGood"
    Public Const DeleteFolder As String = "ask.deleteFolder"
    Public Const DragMove As String = "ask.dragMove"
    Public Const Overwrite As String = "ask.overwrite"
    Public ReadOnly All As String() = {DeleteForGood, DeleteFolder, DragMove, Overwrite}

    ' The F4 editor (Settings > Open with); Notepad when none is set.
    Public Const EditorSetting As String = "open.editor"

    Public Function Asks(file As SettingsStore.SettingsFile, key As String) As Boolean
        Return Not String.Equals(file.GetString(key), "no", StringComparison.OrdinalIgnoreCase)
    End Function
End Module

Friend NotInheritable Class DialogPalette
    Public ReadOnly Property IsClassic As Boolean
    Public ReadOnly Property IsDarkTitleBar As Boolean
    Public ReadOnly Property WindowSurface As Brush
    Public ReadOnly Property RaisedSurface As Brush
    Public ReadOnly Property EditSurface As Brush
    Public ReadOnly Property EditText As Brush
    Public ReadOnly Property TextPrimary As Brush
    Public ReadOnly Property TextMuted As Brush
    Public ReadOnly Property TextDisabled As Brush
    Public ReadOnly Property ButtonSurface As Brush
    Public ReadOnly Property ButtonText As Brush
    Public ReadOnly Property ButtonDisabledText As Brush
    Public ReadOnly Property Border As Brush
    Public ReadOnly Property Accent As Brush
    Public ReadOnly Property SelectedSurface As Brush
    Public ReadOnly Property SelectedText As Brush
    Public ReadOnly Property HoverSurface As Brush
    Public ReadOnly Property HelpRole As Func(Of String, Brush)

    Private Sub New(isClassic As Boolean, isDarkTitleBar As Boolean, windowSurface As Brush, raisedSurface As Brush,
                    editSurface As Brush, editText As Brush, textPrimary As Brush, textMuted As Brush, textDisabled As Brush,
                    buttonSurface As Brush, buttonText As Brush, buttonDisabledText As Brush, border As Brush, accent As Brush,
                    selectedSurface As Brush, selectedText As Brush, hoverSurface As Brush, helpRole As Func(Of String, Brush))
        Me.IsClassic = isClassic
        Me.IsDarkTitleBar = isDarkTitleBar
        Me.WindowSurface = windowSurface
        Me.RaisedSurface = raisedSurface
        Me.EditSurface = editSurface
        Me.EditText = editText
        Me.TextPrimary = textPrimary
        Me.TextMuted = textMuted
        Me.TextDisabled = textDisabled
        Me.ButtonSurface = buttonSurface
        Me.ButtonText = buttonText
        Me.ButtonDisabledText = buttonDisabledText
        Me.Border = border
        Me.Accent = accent
        Me.SelectedSurface = selectedSurface
        Me.SelectedText = selectedText
        Me.HoverSurface = hoverSurface
        Me.HelpRole = helpRole
    End Sub

    Public Shared Function Resolve(owner As Window, role As Func(Of String, Brush),
                                   Optional classicScheme As PanelScheme = Nothing) As DialogPalette
        Dim scheme = If(classicScheme, RunDialogParts.ClassicSchemeOf(owner))
        If scheme IsNot Nothing AndAlso Not CommanderWindow.InHighContrast Then
            Dim btnSurface = scheme.Brush("keybar.surface")
            Dim btnText = scheme.Brush("keybar.text")
            Dim btnDisabled = If(ThemePalette.ContrastRatio(scheme.ColorOf("hidden"), scheme.ColorOf("keybar.surface")) >= 3.0,
                                 scheme.Brush("hidden"), btnText)
            Dim border = scheme.Brush("frame")
            Dim helpRole As Func(Of String, Brush) = Function(name As String) As Brush
                                                         Select Case name
                                                             Case "Control" : Return btnSurface
                                                             Case "TextPrimary" : Return btnText
                                                             Case "Border" : Return border
                                                             Case Else : Return role(name)
                                                         End Select
                                                     End Function
            Return New DialogPalette(True, scheme.IsDark,
                                     scheme.Brush("surface"), scheme.Brush("surface"),
                                     scheme.Brush("cmdline.surface"), scheme.Brush("cmdline.text"),
                                     scheme.Brush("text"), scheme.Brush("hidden"), scheme.Brush("hidden"),
                                     btnSurface, btnText, btnDisabled,
                                     border, scheme.Brush("cursor.frame"),
                                     scheme.Brush("cursor.bar"), scheme.Brush("cursor.text"),
                                     scheme.Brush("cursor.bar"), helpRole)
        End If
        Dim textPrimary = role("TextPrimary")
        Dim textDisabled = role("TextDisabled")
        Return New DialogPalette(False, ThemePalette.ResolveIsDark(),
                                 role("SurfaceWindow"), role("SurfaceRaised"),
                                 role("SurfaceSunken"), textPrimary,
                                 textPrimary, role("TextMuted"), textDisabled,
                                 role("Control"), textPrimary, textDisabled,
                                 role("Border"), role("Accent"),
                                 role("SurfaceSelected"), role(If(CommanderWindow.InHighContrast, "AccentInk", "TextPrimary")),
                                 role("ControlHover"), role)
    End Function
End Class

Friend Module RunDialogParts
    Friend Function ClassicSchemeOf(owner As Window) As PanelScheme
        Dim cur = owner
        While cur IsNot Nothing
            Dim commander = TryCast(cur, CommanderWindow)
            If commander IsNot Nothing Then Return commander.ClassicDialogScheme
            cur = cur.Owner
        End While
        Return Nothing
    End Function

    Friend Sub ApplyControlResources(window As Window, palette As DialogPalette)
        If Not palette.IsClassic Then Return
        Dim set_ = window.Resources
        set_("Ctl.Back") = palette.WindowSurface
        set_("Ctl.Raised") = palette.RaisedSurface
        set_("Ctl.Ink") = palette.TextPrimary
        set_("Ctl.Muted") = palette.TextMuted
        set_("Ctl.Disabled") = palette.TextDisabled
        set_("Ctl.Frame") = palette.Border
        set_("Ctl.Hot") = palette.HoverSurface
        set_("Ctl.Accent") = palette.Accent
        set_("Ctl.Selected") = palette.SelectedSurface
        set_("Ctl.SelectedInk") = palette.SelectedText
        set_(SystemColors.ControlBrushKey) = palette.WindowSurface
        set_(SystemColors.HighlightBrushKey) = palette.SelectedSurface
        set_(SystemColors.HighlightTextBrushKey) = palette.SelectedText
        set_(SystemColors.InactiveSelectionHighlightBrushKey) = palette.SelectedSurface
        set_(SystemColors.InactiveSelectionHighlightTextBrushKey) = palette.SelectedText
    End Sub

    Friend Function MakeButton(text As String, palette As DialogPalette) As Button
        Dim btn As New Button() With {.Content = text, .ContentTemplate = If(text.Contains("_"c), ControlLooks.Keyed, Nothing), .MinWidth = 90, .Margin = New Thickness(6, 0, 0, 0), .Padding = New Thickness(10, 2, 10, 2),
                                      .Background = palette.ButtonSurface, .Foreground = palette.ButtonText, .Style = DisabledLook(palette.ButtonDisabledText)}
        If palette.IsClassic Then btn.BorderBrush = palette.Border
        Return btn
    End Function

    Friend Function MakeButton(text As String, role As Func(Of String, Brush)) As Button
        Return MakeButton(text, DialogPalette.Resolve(Nothing, role))
    End Function

    ' The default disabled template paints a near-white box whatever the palette says (FILEDO-0551), so a
    ' disabled button gets a flat one: its own background, caption and frame in the disabled colour.
    Private Function DisabledLook(ink As Brush) As Style
        Dim box As New FrameworkElementFactory(GetType(Border))
        box.SetValue(Border.BackgroundProperty, New TemplateBindingExtension(Control.BackgroundProperty))
        box.SetValue(Border.BorderBrushProperty, ink)
        box.SetValue(Border.BorderThicknessProperty, New Thickness(1))

        Dim caption As New FrameworkElementFactory(GetType(ContentPresenter))
        caption.SetValue(FrameworkElement.MarginProperty, New TemplateBindingExtension(Control.PaddingProperty))
        caption.SetValue(FrameworkElement.HorizontalAlignmentProperty, HorizontalAlignment.Center)
        caption.SetValue(FrameworkElement.VerticalAlignmentProperty, VerticalAlignment.Center)
        caption.SetValue(ContentPresenter.RecognizesAccessKeyProperty, True)
        caption.SetValue(System.Windows.Documents.TextElement.ForegroundProperty, ink)
        box.AppendChild(caption)

        Dim disabled As New Trigger() With {.Property = UIElement.IsEnabledProperty, .Value = False}
        disabled.Setters.Add(New Setter(Control.TemplateProperty, New ControlTemplate(GetType(Button)) With {.VisualTree = box}))
        Dim look As New Style(GetType(Button))
        look.Setters.Add(New Setter(Control.TemplateProperty, FlatButtons.Template))
        look.Triggers.Add(disabled)
        FlatButtons.FrameInHighContrast(look)
        Return look
    End Function

    Friend Function MakeWindow(title As String, palette As DialogPalette) As Window
        Dim window As New Window() With {.Title = title, .SizeToContent = SizeToContent.WidthAndHeight, .ResizeMode = ResizeMode.NoResize,
                                         .WindowStartupLocation = WindowStartupLocation.CenterOwner, .ShowInTaskbar = False,
                                         .Background = palette.WindowSurface, .Foreground = palette.TextPrimary}
        FlatButtons.Dress(window)
        ApplyControlResources(window, palette)
        AddHandler window.SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New System.Windows.Interop.WindowInteropHelper(window).Handle, palette.IsDarkTitleBar)
        Return window
    End Function

    Friend Function MakeWindow(title As String, role As Func(Of String, Brush)) As Window
        Return MakeWindow(title, DialogPalette.Resolve(Nothing, role))
    End Function

    Friend Function ButtonRow(ParamArray buttons As Button()) As StackPanel
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal, .HorizontalAlignment = HorizontalAlignment.Right,
                                          .Margin = New Thickness(0, 12, 0, 0)}
        For Each b In buttons
            row.Children.Add(b)
        Next
        Return row
    End Function
End Module

' One line of text: the destination of F5 and F6, a new folder name, a new name. The first button
' (Start or OK) is the default, so Enter runs it at once; Esc changes nothing.
Public NotInheritable Class TextPrompt
    Public Shared Function Ask(owner As Window, title As String, label As String, initial As String, okText As String,
                               lang As String, role As Func(Of String, Brush), Optional selectLength As Integer = -1,
                               Optional helpSurface As String = "", Optional offered As List(Of String) = Nothing) As String
        Dim input As TextBox = Nothing
        Dim w = Build(owner, title, label, initial, okText, lang, role, selectLength, helpSurface, offered, input)
        Return If(w.ShowDialog() = True, input.Text, Nothing)
    End Function

    ' The window of the question; a click on an offered name puts it into the line.
    Friend Shared Function Build(owner As Window, title As String, label As String, initial As String, okText As String,
                                 lang As String, role As Func(Of String, Brush), selectLength As Integer, helpSurface As String,
                                 offered As List(Of String), ByRef line As TextBox) As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        title = DevicePlace.SanitizeText(title, lang)
        label = DevicePlace.SanitizeText(label, lang)
        Dim w = MakeWindow(title, pal)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 6), .MaxWidth = 640, .TextWrapping = TextWrapping.Wrap})
        Dim input As New TextBox() With {.Text = DevicePlace.DisplayPath(If(initial, ""), lang), .MinWidth = 480, .Background = pal.EditSurface,
                                         .Foreground = pal.EditText, .CaretBrush = pal.EditText, .BorderBrush = pal.Accent}
        AutomationProperties.SetName(input, label)
        stack.Children.Add(input)
        line = input
        If offered IsNot Nothing AndAlso offered.Count > 0 Then
            Dim displayOffered = offered.Select(Function(x) DevicePlace.DisplayPath(x, lang)).ToList()
            Dim names As New ListBox() With {.ItemsSource = displayOffered, .MaxHeight = 160, .Margin = New Thickness(0, 6, 0, 0),
                                             .Background = If(pal.IsClassic, pal.WindowSurface, pal.EditSurface), .Foreground = pal.TextPrimary}
            If pal.IsClassic Then names.BorderBrush = pal.Border
            AutomationProperties.SetName(names, CommanderText.T("dlg.offeredNames", lang))
            AddHandler names.SelectionChanged, Sub() input.Text = If(TryCast(names.SelectedItem, String), input.Text)
            stack.Children.Add(names)
        End If
        Dim ok = MakeButton(okText, pal)
        ok.IsDefault = True
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        cancel.IsCancel = True
        AddHandler ok.Click, Sub() w.DialogResult = True
        Dim buttons = ButtonRow(ok, cancel)
        If helpSurface <> "" Then buttons.Children.Insert(0, CommanderHelp.DialogHelp(w, helpSurface, lang, pal.HelpRole))
        stack.Children.Add(buttons)
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 input.Focus()
                                 If selectLength >= 0 Then input.Select(0, Math.Min(selectLength, input.Text.Length)) Else input.SelectAll()
                             End Sub
        Return w
    End Function
End Class

' A question before acting: the safe answer (Cancel) is the default and has the focus, so Enter and Esc
' both leave everything as it was; only a click or Alt+ the underlined letter acts. With confirmIsDefault
' (the delete questions, FILEDO-1619) the action has both, so Del, Enter deletes; Esc still cancels.
' An elementId names the parts for a screen reader or a test: <id>-title, <id>-body, <id> and cancel.
Public NotInheritable Class ConfirmPrompt
    Public Shared Function Ask(owner As Window, title As String, text As String, yesText As String, lang As String,
                               role As Func(Of String, Brush), Optional helpSurface As String = "",
                               Optional confirmIsDefault As Boolean = False, Optional elementId As String = "") As Boolean
        Dim w = Build(owner, title, text, yesText, lang, role, helpSurface, confirmIsDefault, elementId)
        Return w.ShowDialog().GetValueOrDefault()
    End Function

    Friend Shared Function Build(owner As Window, title As String, text As String, yesText As String, lang As String,
                                 role As Func(Of String, Brush), Optional helpSurface As String = "",
                                 Optional confirmIsDefault As Boolean = False, Optional elementId As String = "") As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        title = DevicePlace.SanitizeText(title, lang)
        text = DevicePlace.SanitizeText(text, lang)
        Dim w = MakeWindow(title, pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim body As New TextBlock() With {.Text = text, .MaxWidth = 560, .TextWrapping = TextWrapping.Wrap}
        stack.Children.Add(body)
        Dim yes = MakeButton("_" & yesText, pal)
        Dim no = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        If elementId <> "" Then
            AutomationProperties.SetAutomationId(w, elementId & "-title")
            AutomationProperties.SetAutomationId(body, elementId & "-body")
            AutomationProperties.SetAutomationId(yes, elementId)
            AutomationProperties.SetAutomationId(no, "cancel")
        End If
        Dim defaultButton = If(confirmIsDefault, yes, no)
        defaultButton.IsDefault = True
        no.IsCancel = True
        AddHandler yes.Click, Sub() w.DialogResult = True
        Dim buttons = ButtonRow(yes, no)
        If helpSurface <> "" Then buttons.Children.Insert(0, CommanderHelp.DialogHelp(w, helpSurface, lang, pal.HelpRole))
        stack.Children.Add(buttons)
        w.Content = stack
        AddHandler w.Loaded, Sub() defaultButton.Focus()
        Return w
    End Function
End Class

' Alt+A: four three-state boxes that start as the selection has them (ticked: all have it, empty: none,
' filled: some); only a box the owner changed becomes a "+x" or "-x".
Public NotInheritable Class AttributesPrompt
    Private Shared ReadOnly Flags As FileAttributes() = {FileAttributes.ReadOnly, FileAttributes.Hidden, FileAttributes.System, FileAttributes.Archive}
    Private Shared ReadOnly Letters As String() = {"r", "h", "s", "a"}
    Private Shared ReadOnly TextKeys As String() = {"attr.readonly", "attr.hidden", "attr.system", "attr.archive"}

    ' The changes ("+r", "-h" ..) and whether folders are entered; Nothing when cancelled or unchanged.
    Public Shared Function Ask(owner As Window, items As IList(Of PanelItem), lang As String, role As Func(Of String, Brush),
                               ByRef recurse As Boolean) As List(Of String)
        Dim pal = DialogPalette.Resolve(owner, role)
        Dim w = MakeWindow(CommanderText.T("attr.title", lang), pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim boxes As New List(Of CheckBox)()
        Dim starts As New List(Of Boolean?)()
        For i = 0 To Flags.Length - 1
            Dim flag = Flags(i)
            Dim count = items.Where(Function(it) (it.Attributes And flag) = flag).Count()
            Dim start As Boolean? = If(count = 0, False, If(count = items.Count, CType(True, Boolean?), Nothing))
            Dim box As New CheckBox() With {.Content = "_" & CommanderText.T(TextKeys(i), lang), .IsThreeState = True, .IsChecked = start,
                                            .Margin = New Thickness(0, 2, 0, 2), .Foreground = pal.TextPrimary}
            If i = 0 Then AutomationProperties.SetAutomationId(box, "help:flags")
            boxes.Add(box)
            starts.Add(start)
            stack.Children.Add(box)
        Next
        Dim deep As New CheckBox() With {.Content = CommanderText.T("attr.recurse", lang), .Margin = New Thickness(0, 8, 0, 0),
                                         .Foreground = pal.TextPrimary, .Visibility = If(items.Any(Function(it) it.IsFolder), Visibility.Visible, Visibility.Collapsed)}
        AutomationProperties.SetAutomationId(deep, "help:recurse")
        stack.Children.Add(deep)
        stack.Children.Add(New TextBlock() With {.Text = CommanderText.T("attr.hint", lang), .Margin = New Thickness(0, 8, 0, 0),
                                                 .MaxWidth = 420, .TextWrapping = TextWrapping.Wrap, .Foreground = pal.TextMuted})
        Dim ok = MakeButton(CommanderText.T("dlg.start", lang), pal)
        ok.IsDefault = True
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        cancel.IsCancel = True
        AddHandler ok.Click, Sub() w.DialogResult = True
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.Attributes, lang, pal.HelpRole), ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() boxes(0).Focus()
        If w.ShowDialog() <> True Then Return Nothing
        recurse = deep.IsChecked.GetValueOrDefault()
        Dim changes As New List(Of String)()
        For i = 0 To boxes.Count - 1
            Dim now = boxes(i).IsChecked
            If Not now.HasValue OrElse Nullable.Equals(now, starts(i)) Then Continue For
            changes.Add(If(now.Value, "+", "-") & Letters(i))
        Next
        Return If(changes.Count = 0, Nothing, changes)
    End Function
End Class

' Change dates: one date and time for the chosen stamps (modified by default).
Public NotInheritable Class DatesPrompt
    Public Const Format As String = "yyyy-MM-dd HH:mm:ss"

    Public Shared Function TryParse(text As String, ByRef value As DateTime) As Boolean
        Dim t = If(text, "").Trim()
        Return DateTime.TryParseExact(t, {Format, "yyyy-MM-dd HH:mm", "yyyy-MM-dd"}, CultureInfo.InvariantCulture, DateTimeStyles.None, value)
    End Function

    ' True when the owner chose a date; the stamps and the folder switch come back by reference.
    Public Shared Function Ask(owner As Window, initial As DateTime, anyFolder As Boolean, lang As String, role As Func(Of String, Brush),
                               ByRef stamp As DateTime, ByRef modified As Boolean, ByRef created As Boolean,
                               ByRef accessed As Boolean, ByRef recurse As Boolean) As Boolean
        Dim pal = DialogPalette.Resolve(owner, role)
        Dim w = MakeWindow(CommanderText.T("dates.title", lang), pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = CommanderText.T("dates.when", lang), .Margin = New Thickness(0, 0, 0, 6)})
        Dim input As New TextBox() With {.Text = initial.ToString(Format, CultureInfo.InvariantCulture), .MinWidth = 260,
                                         .Background = pal.EditSurface, .Foreground = pal.EditText, .CaretBrush = pal.EditText, .BorderBrush = pal.Accent}
        AutomationProperties.SetName(input, CommanderText.T("dates.when", lang))
        AutomationProperties.SetAutomationId(input, "help:date")
        stack.Children.Add(input)
        Dim bad As New TextBlock() With {.Text = CommanderText.T("dates.bad", lang), .Foreground = pal.TextMuted, .Visibility = Visibility.Collapsed}
        stack.Children.Add(bad)
        Dim mBox As New CheckBox() With {.Content = "_" & CommanderText.T("dates.modified", lang), .IsChecked = True, .Margin = New Thickness(0, 8, 0, 2), .Foreground = pal.TextPrimary}
        AutomationProperties.SetAutomationId(mBox, "help:stamps")
        Dim cBox As New CheckBox() With {.Content = CommanderText.T("dates.created", lang), .Margin = New Thickness(0, 2, 0, 2), .Foreground = pal.TextPrimary}
        Dim aBox As New CheckBox() With {.Content = CommanderText.T("dates.accessed", lang), .Margin = New Thickness(0, 2, 0, 2), .Foreground = pal.TextPrimary}
        Dim deep As New CheckBox() With {.Content = CommanderText.T("attr.recurse", lang), .Margin = New Thickness(0, 8, 0, 0), .Foreground = pal.TextPrimary,
                                         .Visibility = If(anyFolder, Visibility.Visible, Visibility.Collapsed)}
        For Each b In {mBox, cBox, aBox, deep}
            stack.Children.Add(b)
        Next
        Dim ok = MakeButton(CommanderText.T("dlg.start", lang), pal)
        ok.IsDefault = True
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), pal)
        cancel.IsCancel = True
        Dim chosen As DateTime
        AddHandler ok.Click, Sub()
                                 If TryParse(input.Text, chosen) AndAlso (mBox.IsChecked = True OrElse cBox.IsChecked = True OrElse aBox.IsChecked = True) Then
                                     w.DialogResult = True
                                 Else
                                     bad.Visibility = Visibility.Visible
                                 End If
                             End Sub
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.Dates, lang, pal.HelpRole), ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 input.Focus()
                                 input.SelectAll()
                             End Sub
        If w.ShowDialog() <> True Then Return False
        stamp = chosen
        modified = mBox.IsChecked.GetValueOrDefault()
        created = cBox.IsChecked.GetValueOrDefault()
        accessed = aBox.IsChecked.GetValueOrDefault()
        recurse = deep.IsChecked.GetValueOrDefault()
        Return True
    End Function
End Class

' The files a run kept as they were, one path per line, to read or copy.
Public NotInheritable Class KeptListWindow
    Public Shared Sub Show(owner As Window, record As RunRecord, lang As String, role As Func(Of String, Brush))
        Build(owner, record, lang, role).ShowDialog()
    End Sub

    Friend Shared Function Build(owner As Window, record As RunRecord, lang As String, role As Func(Of String, Brush)) As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        Dim w = MakeWindow(CommanderText.T("kept.title", lang), pal)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(900, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(560, SystemParameters.WorkArea.Height * 0.6)
        Dim lines As New List(Of String)(record.Clashes.Select(Function(p) DevicePlace.DisplayPath(p, lang)))
        If Not record.ClashesComplete OrElse record.ClashCount > record.Clashes.Count Then
            lines.Add(String.Format(CultureInfo.CurrentCulture, CommanderText.T("kept.more", lang), record.Clashes.Count))
        End If
        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim close = MakeButton(CommanderText.T("info.close", lang), pal)
        close.IsCancel = True
        close.IsDefault = True
        close.HorizontalAlignment = HorizontalAlignment.Right
        close.Margin = New Thickness(0, 8, 0, 0)
        DockPanel.SetDock(close, Dock.Bottom)
        layout.Children.Add(close)
        Dim box As New TextBox() With {.Text = String.Join(Environment.NewLine, lines), .IsReadOnly = True,
                                       .VerticalScrollBarVisibility = ScrollBarVisibility.Auto, .HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
                                       .Background = pal.EditSurface, .Foreground = pal.EditText, .CaretBrush = pal.EditText, .BorderBrush = pal.Border}
        AutomationProperties.SetName(box, w.Title)
        layout.Children.Add(box)
        w.Content = layout
        AddHandler w.Loaded, Sub() box.Focus()
        Return w
    End Function
End Class
