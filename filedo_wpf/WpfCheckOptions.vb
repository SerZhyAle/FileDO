Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports System.Windows.Media
Imports Sza.UiKit.Glyphs
Imports Sza.UiKit.Theme

' Shared pure-WPF control builders using Sza.UiKit ThemeResources (zero hardcoded colors)
' and LayoutProbe-safe sizing/automation attributes.
Friend Module WpfControlKit

    ' FileDO's own three control templates (ControlStyles.xaml). Every other control takes a Kit.* style: a stock
    ' WPF template paints its own light-theme colours, so its text is lost on the dark theme.
    Private ReadOnly OwnStyles As New Lazy(Of ResourceDictionary)(
        Function() New ResourceDictionary() With {
            .Source = New Uri("/filedo_win;component/ControlStyles.xaml", UriKind.Relative)
        })

    Public Sub ApplyKitStyle(ctrl As FrameworkElement, styleKey As String)
        ctrl.SetResourceReference(FrameworkElement.StyleProperty, styleKey)
    End Sub

    Public Sub ApplyOwnStyle(ctrl As FrameworkElement, styleKey As String)
        ctrl.Style = OwnStyle(styleKey)
    End Sub

    ' For a style handed to a list or a view rather than set on one element.
    Public Function OwnStyle(styleKey As String) As Style
        Return DirectCast(OwnStyles.Value(styleKey), Style)
    End Function

    ' Merges ControlStyles.xaml after KitApp's Generic.xaml so Dialog.* answer button overrides win
    ' (fixes FocusRect hugging/clipping label text in Sza.UiKit 0.15.0; tracked in fms-lite:FMSWIN-1089).
    Friend Sub ApplyDialogStyleOverrides(resources As ResourceDictionary)
        If resources Is Nothing Then Return
        Dim dict = OwnStyles.Value
        Dim merged = resources.MergedDictionaries
        If Not merged.Contains(dict) Then merged.Add(dict)
    End Sub

    ' The role a status text is written in. Success, Info, Warning and Danger are mark and fill tones; as text
    ' they do not reach 4.5:1 on every surface, the matching *Ink roles do.
    Public Function TextInk(role As String) As String
        Select Case role
            Case "Success", "Info", "Warning", "Danger" : Return role & "Ink"
            Case Else : Return role
        End Select
    End Function

    Public Function MakeCard(Optional margin As Thickness = Nothing) As Border
        Dim b As New Border() With {
            .BorderThickness = New Thickness(1),
            .CornerRadius = New CornerRadius(6),
            .Padding = New Thickness(16, 14, 16, 14),
            .Margin = If(margin = New Thickness(), New Thickness(0, 0, 0, 12), margin),
            .UseLayoutRounding = True,
            .SnapsToDevicePixels = True
        }
        b.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("SurfaceRaised"))
        b.SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))
        Return b
    End Function

    Public Sub SetCardAccent(card As Border, destructive As Boolean)
        If card Is Nothing Then Return
        If destructive Then
            card.BorderThickness = New Thickness(2)
            card.SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Danger"))
        Else
            card.BorderThickness = New Thickness(1)
            card.SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))
        End If
    End Sub

    ' The stock bar keeps its template and takes the palette's fill and track: left alone it paints Windows' green.
    Public Function MakeProgressBar() As ProgressBar
        Dim bar As New ProgressBar() With {.Height = 14, .Minimum = 0, .Maximum = 100}
        bar.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Accent"))
        bar.SetResourceReference(Control.BackgroundProperty, ThemeResources.Key("Control"))
        bar.SetResourceReference(Control.BorderBrushProperty, ThemeResources.Key("Border"))
        Return bar
    End Function

    Public Function MakeStepHeader(text As String) As TextBlock
        Dim tb As New TextBlock() With {
            .Text = If(text, ""),
            .FontSize = 14,
            .FontWeight = FontWeights.SemiBold,
            .TextWrapping = TextWrapping.Wrap,
            .Margin = New Thickness(0, 0, 0, 6)
        }
        tb.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("Accent"))
        Return tb
    End Function

    Public Function MakeLabel(text As String, Optional role As String = "TextPrimary", Optional bold As Boolean = False) As TextBlock
        Dim tb As New TextBlock() With {
            .Text = If(text, ""),
            .TextWrapping = TextWrapping.Wrap,
            .FontWeight = If(bold, FontWeights.SemiBold, FontWeights.Normal),
            .Margin = New Thickness(0, 2, 0, 4)
        }
        tb.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(TextInk(role)))
        Return tb
    End Function

    Public Function MakeMonoTextBox(accessibleName As String, Optional isReadOnly As Boolean = False) As TextBox
        Dim tb As New TextBox() With {
            .FontFamily = New FontFamily("Consolas"),
            .IsReadOnly = isReadOnly,
            .MinHeight = 28,
            .Padding = New Thickness(8, 4, 8, 4),
            .VerticalContentAlignment = VerticalAlignment.Center
        }
        ApplyKitStyle(tb, "Kit.TextBox")
        AutomationProperties.SetName(tb, accessibleName)
        Return tb
    End Function

    Public Function MakeTextBox(accessibleName As String, Optional width As Double = Double.NaN) As TextBox
        Dim tb As New TextBox() With {
            .MinHeight = 28,
            .Padding = New Thickness(8, 4, 8, 4),
            .VerticalContentAlignment = VerticalAlignment.Center
        }
        ApplyKitStyle(tb, "Kit.TextBox")
        If Not Double.IsNaN(width) Then tb.Width = width
        AutomationProperties.SetName(tb, accessibleName)
        Return tb
    End Function

    ' Wraps a TextBox with a non-interactive muted placeholder overlay shown while the box is empty.
    Public Function WrapWithPlaceholder(box As TextBox, placeholderText As String, ByRef placeholderLabel As TextBlock) As Grid
        Dim host As New Grid() With {
            .VerticalAlignment = VerticalAlignment.Center
        }
        If Not Double.IsNaN(box.Width) Then
            host.Width = box.Width
            box.Width = Double.NaN
        End If
        Dim lbl As New TextBlock() With {
            .Text = If(placeholderText, ""),
            .IsHitTestVisible = False,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(10, 0, 8, 0),
            .Visibility = If(String.IsNullOrEmpty(box.Text) AndAlso Not String.IsNullOrEmpty(placeholderText),
                             Visibility.Visible, Visibility.Collapsed)
        }
        lbl.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextMuted"))
        AddHandler box.TextChanged,
            Sub()
                lbl.Visibility = If(String.IsNullOrEmpty(box.Text) AndAlso Not String.IsNullOrEmpty(lbl.Text),
                                    Visibility.Visible, Visibility.Collapsed)
            End Sub
        host.Children.Add(box)
        host.Children.Add(lbl)
        placeholderLabel = lbl
        Return host
    End Function

    Public Function MakeCheckBox(caption As String, Optional margin As Thickness = Nothing) As CheckBox
        Dim tb As New TextBlock() With {
            .Text = If(caption, ""),
            .TextWrapping = TextWrapping.Wrap
        }
        Dim cb As New CheckBox() With {
            .Content = tb,
            .MinHeight = 28,
            .VerticalContentAlignment = VerticalAlignment.Center,
            .Margin = If(margin = New Thickness(), New Thickness(0, 2, 16, 2), margin)
        }
        ApplyKitStyle(cb, "Kit.CheckBox")
        AutomationProperties.SetName(cb, If(caption, ""))
        Return cb
    End Function

    Public Function MakeRadioButton(caption As String, groupName As String, Optional margin As Thickness = Nothing) As RadioButton
        Dim tb As New TextBlock() With {
            .Text = If(caption, ""),
            .TextWrapping = TextWrapping.Wrap
        }
        Dim rb As New RadioButton() With {
            .Content = tb,
            .GroupName = groupName,
            .MinHeight = 28,
            .VerticalContentAlignment = VerticalAlignment.Center,
            .Margin = If(margin = New Thickness(), New Thickness(0, 2, 14, 2), margin)
        }
        ApplyKitStyle(rb, "Kit.RadioButton")
        AutomationProperties.SetName(rb, If(caption, ""))
        Return rb
    End Function

    Public Sub SetToggleCaption(ctrl As ContentControl, caption As String)
        If ctrl Is Nothing Then Return
        Dim tb = TryCast(ctrl.Content, TextBlock)
        If tb IsNot Nothing Then
            tb.Text = If(caption, "")
        Else
            ctrl.Content = If(caption, "")
        End If
        AutomationProperties.SetName(ctrl, If(caption, ""))
    End Sub

    Public Function MakeComboBox(accessibleName As String, Optional editable As Boolean = False, Optional width As Double = Double.NaN) As ComboBox
        Dim cb As New ComboBox() With {
            .IsEditable = editable,
            .MinHeight = 28,
            .Padding = New Thickness(6, 3, 6, 3),
            .VerticalContentAlignment = VerticalAlignment.Center
        }
        If editable Then
            cb.Style = DirectCast(OwnStyles.Value("FileDo.EditableComboBox"), Style)
        Else
            ApplyKitStyle(cb, "Kit.ComboBox")
        End If
        If Not Double.IsNaN(width) Then cb.Width = width
        AutomationProperties.SetName(cb, accessibleName)
        Return cb
    End Function

    Public Function MakeGlyphButton(caption As String, glyphId As String, Optional toneRole As String = Nothing, Optional margin As Thickness = Nothing) As Button
        Dim sp As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .VerticalAlignment = VerticalAlignment.Center
        }
        Dim txt As New TextBlock() With {
            .Text = If(caption, ""),
            .VerticalAlignment = VerticalAlignment.Center
        }
        If Not String.IsNullOrEmpty(glyphId) Then
            Dim g As New KitGlyph() With {
                .GlyphId = glyphId,
                .Side = 16,
                .Margin = New Thickness(0, 0, 6, 0),
                .VerticalAlignment = VerticalAlignment.Center
            }
            sp.Children.Add(g)
        End If
        sp.Children.Add(txt)

        Dim btn As New Button() With {
            .Content = sp,
            .MinHeight = 28,
            .MinWidth = 28,
            .Padding = New Thickness(10, 4, 10, 4),
            .Margin = If(margin = New Thickness(), New Thickness(0, 0, 8, 0), margin),
            .Style = DirectCast(OwnStyles.Value("FileDo.Button"), Style)
        }
        ApplyButtonTone(btn, toneRole)
        ' The caption and the glyph carry their own ink, so a button that turns on or off is inked again.
        AddHandler btn.IsEnabledChanged, Sub() ApplyButtonTone(btn, toneRole)
        AutomationProperties.SetName(btn, If(caption, ""))
        Return btn
    End Function

    Public Sub UpdateGlyphButtonText(btn As Button, newCaption As String, Optional newGlyphId As String = Nothing)
        If btn Is Nothing Then Return
        Dim sp = TryCast(btn.Content, StackPanel)
        If sp IsNot Nothing Then
            For Each child In sp.Children
                Dim tb = TryCast(child, TextBlock)
                If tb IsNot Nothing Then tb.Text = If(newCaption, "")
                If newGlyphId IsNot Nothing Then
                    Dim g = TryCast(child, KitGlyph)
                    If g IsNot Nothing Then g.GlyphId = newGlyphId
                End If
            Next
        Else
            btn.Content = If(newCaption, "")
        End If
        AutomationProperties.SetName(btn, If(newCaption, ""))
    End Sub

    Public Sub ApplyButtonTone(btn As Button, toneRole As String)
        If btn Is Nothing Then Return
        Dim sp = TryCast(btn.Content, StackPanel)
        If String.Equals(toneRole, "Accent", StringComparison.Ordinal) AndAlso btn.IsEnabled Then
            btn.SetResourceReference(Control.BackgroundProperty, ThemeResources.Key("Accent"))
            btn.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("AccentInk"))
            btn.SetResourceReference(Control.BorderBrushProperty, ThemeResources.Key("Accent"))
            SetButtonInnerInk(sp, "AccentInk")
        ElseIf String.Equals(toneRole, "Danger", StringComparison.Ordinal) AndAlso btn.IsEnabled Then
            ' DangerInk is danger-coloured text for a neutral surface; on the danger fill it is red on red.
            btn.SetResourceReference(Control.BackgroundProperty, ThemeResources.Key("Danger"))
            btn.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("SurfaceRaised"))
            btn.SetResourceReference(Control.BorderBrushProperty, ThemeResources.Key("Danger"))
            SetButtonInnerInk(sp, "SurfaceRaised")
        Else
            Dim ink = If(btn.IsEnabled, "TextPrimary", "TextDisabled")
            btn.SetResourceReference(Control.BackgroundProperty, ThemeResources.Key("Control"))
            btn.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key(ink))
            btn.SetResourceReference(Control.BorderBrushProperty, ThemeResources.Key("Border"))
            SetButtonInnerInk(sp, ink)
        End If
    End Sub

    Private Sub SetButtonInnerInk(sp As StackPanel, inkRole As String)
        If sp Is Nothing Then Return
        For Each child In sp.Children
            Dim g = TryCast(child, KitGlyph)
            If g IsNot Nothing Then g.SetResourceReference(KitGlyph.InkProperty, ThemeResources.Key(inkRole))
            Dim tb = TryCast(child, TextBlock)
            If tb IsNot Nothing Then tb.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(inkRole))
        Next
    End Sub

    Public Function MakeBadge(text As String, bgRole As String, fgRole As String) As Border
        Dim tb As New TextBlock() With {
            .Text = If(text, ""),
            .FontSize = 11.5,
            .FontWeight = FontWeights.SemiBold,
            .TextWrapping = TextWrapping.NoWrap
        }
        tb.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(TextInk(fgRole)))
        Dim b As New Border() With {
            .Child = tb,
            .CornerRadius = New CornerRadius(4),
            .Padding = New Thickness(8, 3, 8, 3),
            .Margin = New Thickness(0, 0, 8, 4),
            .BorderThickness = New Thickness(1)
        }
        b.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key(bgRole))
        b.SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))
        Return b
    End Function

    Public Sub UpdateBadge(badge As Border, text As String, bgRole As String, fgRole As String)
        If badge Is Nothing Then Return
        Dim tb = TryCast(badge.Child, TextBlock)
        If tb IsNot Nothing Then
            tb.Text = If(text, "")
            tb.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(TextInk(fgRole)))
        End If
        badge.SetResourceReference(Border.BackgroundProperty, ThemeResources.Key(bgRole))
    End Sub

End Module

' Paired PasswordBox + reveal TextBox helper (no PasswordBox data-binding).
Friend NotInheritable Class SecretPairControl

    Public ReadOnly Host As New Grid()
    Public ReadOnly PasswordBox As New PasswordBox()
    Public ReadOnly RevealBox As New TextBox()
    Private _syncing As Boolean = False
    Private _revealed As Boolean = False

    Public Event TextChanged()

    Public Sub New(accessibleName As String, Optional width As Double = Double.NaN)
        WpfControlKit.ApplyOwnStyle(PasswordBox, "FileDo.PasswordBox")
        WpfControlKit.ApplyKitStyle(RevealBox, "Kit.TextBox")
        PasswordBox.MinHeight = 28
        PasswordBox.Padding = New Thickness(8, 4, 8, 4)
        PasswordBox.VerticalContentAlignment = VerticalAlignment.Center
        RevealBox.MinHeight = 28
        RevealBox.Padding = New Thickness(8, 4, 8, 4)
        RevealBox.VerticalContentAlignment = VerticalAlignment.Center
        RevealBox.Visibility = Visibility.Collapsed
        If Not Double.IsNaN(width) Then
            PasswordBox.Width = width
            RevealBox.Width = width
            Host.Width = width
        End If
        AutomationProperties.SetName(PasswordBox, accessibleName)
        AutomationProperties.SetName(RevealBox, accessibleName)

        AddHandler PasswordBox.PasswordChanged,
            Sub()
                If _syncing Then Return
                _syncing = True
                RevealBox.Text = PasswordBox.Password
                _syncing = False
                RaiseEvent TextChanged()
            End Sub
        AddHandler RevealBox.TextChanged,
            Sub()
                If _syncing Then Return
                _syncing = True
                PasswordBox.Password = RevealBox.Text
                _syncing = False
                RaiseEvent TextChanged()
            End Sub

        Host.Children.Add(PasswordBox)
        Host.Children.Add(RevealBox)
    End Sub

    Public Property Text As String
        Get
            Return If(_revealed, RevealBox.Text, PasswordBox.Password)
        End Get
        Set(value As String)
            Dim v = If(value, "")
            _syncing = True
            PasswordBox.Password = v
            RevealBox.Text = v
            _syncing = False
            RaiseEvent TextChanged()
        End Set
    End Property

    Public Property Revealed As Boolean
        Get
            Return _revealed
        End Get
        Set(value As Boolean)
            _revealed = value
            If value Then
                RevealBox.Text = PasswordBox.Password
                PasswordBox.Visibility = Visibility.Collapsed
                RevealBox.Visibility = Visibility.Visible
            Else
                PasswordBox.Password = RevealBox.Text
                RevealBox.Visibility = Visibility.Collapsed
                PasswordBox.Visibility = Visibility.Visible
            End If
        End Set
    End Property

    Public Sub UpdateAccessibleName(name As String)
        AutomationProperties.SetName(PasswordBox, name)
        AutomationProperties.SetName(RevealBox, name)
    End Sub

End Class

' WPF port of filedo_win_vb/CheckOptions.vb: all 29 CLI flags of `filedo check`.
Public NotInheritable Class WpfCheckOptionsPanel
    Inherits StackPanel

    Public Event Changed()

    Private Enum FlagKind
        Bool
        Number
        Text
        Choice
        OpenFile
        SaveFile
        ExclusivePair
    End Enum

    Private NotInheritable Class FlagControl
        Public Property Name As String
        Public Property Kind As FlagKind
        Public Property CheckEditor As CheckBox
        Public Property ComboEditor As ComboBox
        Public Property TextEditor As TextBox
        Public Property PairNames As String()
        Public Property PairDefaultRadio As RadioButton
        Public Property PairRadios As RadioButton()
        Public Property ChoiceValues As String()
        Public Property IsAdvanced As Boolean
    End Class

    Private Shared ReadOnly DecimalOptions As String() = {
        "min-mb", "max-mb", "max-seconds", "threshold", "warmup", "warmup-idle",
        "ewma-alpha", "ewma-high-frac", "ewma-low-frac"}

    Private Shared Function IsValidNumber(name As String, value As String) As Boolean
        If Array.IndexOf(DecimalOptions, name) >= 0 Then Return WpfUiHelpers.IsDecimalNumber(value)
        If value.Length > 1 AndAlso value(0) = "0"c Then Return False
        Return WpfUiHelpers.IsWholeNumber(value)
    End Function

    Private Shared _nextInstanceId As Integer = 0
    Private ReadOnly _instanceId As Integer
    Private ReadOnly _ownerProvider As Func(Of IntPtr)
    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _flags As New List(Of FlagControl)()
    Private _suspendEvents As Boolean = False
    Private _reportFlag As FlagControl
    Private _reportFileFlag As FlagControl
    Private _reportFileRow As UIElement
    Private _advancedToggleBtn As Button
    Private _advancedPanel As StackPanel
    Private _advancedExpanded As Boolean = False

    Public Sub New(Optional ownerProvider As Func(Of IntPtr) = Nothing)
        _instanceId = System.Threading.Interlocked.Increment(_nextInstanceId)
        _ownerProvider = ownerProvider
        _dict = Localization.GetDict(ShellSettings.Language())
        Orientation = Orientation.Vertical
        Margin = New Thickness(0, 6, 0, 0)
        UseLayoutRounding = True
        BuildContent()
    End Sub

    Private Function OwnerHandle() As IntPtr
        If _ownerProvider Is Nothing Then Return IntPtr.Zero
        Return _ownerProvider.Invoke()
    End Function

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return key
    End Function

    Private Sub BuildContent()
        Dim commonHint = WpfControlKit.MakeLabel(L("chk_common_hint"), "TextMuted")
        commonHint.Margin = New Thickness(0, 0, 0, 6)
        Children.Add(commonHint)

        Dim commonFlow As New WrapPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 0, 0, 2)
        }
        commonFlow.Children.Add(MakeChoice(
            "mode",
            New String() {"quick", "balanced", "deep", "full"},
            L("chk_lbl_mode"),
            L("chk_default"),
            New String() {L("chk_mode_quick"), L("chk_mode_balanced"), L("chk_mode_deep"), L("chk_mode_full")},
            isAdvanced:=False))
        commonFlow.Children.Add(MakeField("threshold", FlagKind.Number, displayLabel:=L("chk_lbl_threshold"), isAdvanced:=False))
        commonFlow.Children.Add(MakeChoice(
            "single-reader",
            New String() {"auto", "on", "off"},
            L("chk_lbl_single_reader"),
            L("chk_default"),
            New String() {L("chk_sr_auto"), L("chk_sr_on"), L("chk_sr_off")},
            isAdvanced:=False))
        commonFlow.Children.Add(MakeChoice(
            "report",
            New String() {"csv", "json"},
            L("chk_lbl_report"),
            L("chk_report_none"),
            New String() {L("chk_report_csv"), L("chk_report_json")},
            isAdvanced:=False))
        _reportFlag = _flags(_flags.Count - 1)
        Children.Add(commonFlow)

        _reportFileRow = MakePathField("report-file", isSave:=True, displayLabel:=L("chk_lbl_report_file"), isAdvanced:=False)
        _reportFileFlag = _flags(_flags.Count - 1)
        _reportFileRow.Visibility = Visibility.Collapsed
        Children.Add(_reportFileRow)

        _advancedToggleBtn = WpfControlKit.MakeGlyphButton(L("chk_advanced_show"), "nav.expand", Nothing, New Thickness(0, 4, 0, 2))
        _advancedToggleBtn.HorizontalAlignment = HorizontalAlignment.Left
        AutomationProperties.SetAutomationId(_advancedToggleBtn, "check:advanced-toggle")
        AddHandler _advancedToggleBtn.Click, Sub() ToggleAdvanced()
        Children.Add(_advancedToggleBtn)

        _advancedPanel = New StackPanel() With {
            .Orientation = Orientation.Vertical,
            .Visibility = Visibility.Collapsed,
            .Margin = New Thickness(0, 4, 0, 0)
        }
        Dim advNotice = WpfControlKit.MakeLabel(L("chk_panel_hint"), "TextMuted")
        advNotice.Margin = New Thickness(0, 2, 0, 4)
        _advancedPanel.Children.Add(advNotice)

        BuildGroup(_advancedPanel, "chk_group_scope", New String() {
            "min-mb|number", "max-mb|number", "include-ext|text", "exclude-ext|text",
            "max-files|number", "max-seconds|number", "good-list|open-file"
        }, isAdvanced:=True)

        BuildGroup(_advancedPanel, "chk_group_reading", New String() {
            "warmup|number", "warmup-idle|number", "workers|number", "buf-kb|number",
            "balanced-min-mb|number"
        }, isAdvanced:=True)

        BuildGroup(_advancedPanel, "chk_group_pacing", New String() {
            "hdd-sleep-ms|number", "max-sleep-ms|number", "sleep-step-ms|number",
            "ewma-alpha|number", "ewma-high-frac|number", "ewma-low-frac|number"
        }, isAdvanced:=True)

        BuildGroup(_advancedPanel, "chk_group_run", New String() {
            "dry-run|bool", "resume|bool",
            "precount,no-precount|exclusive", "verbose,quiet|exclusive"
        }, isAdvanced:=True)

        Children.Add(_advancedPanel)
    End Sub

    Private Sub BuildGroup(container As Panel, titleKey As String, specs As String(), isAdvanced As Boolean)
        Dim head = WpfControlKit.MakeLabel(L(titleKey), "TextPrimary", bold:=True)
        head.Margin = New Thickness(0, 8, 0, 4)
        container.Children.Add(head)

        Dim flow As New WrapPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 0, 0, 4)
        }
        Dim extraRows As New List(Of UIElement)()

        For Each spec In specs
            Dim parts = spec.Split("|"c)
            Dim name = parts(0)
            Select Case parts(1)
                Case "bool" : flow.Children.Add(MakeBool(name, isAdvanced))
                Case "choice"
                    Dim vals = parts(2).Split(","c)
                    flow.Children.Add(MakeChoice(name, vals, Nothing, L("chk_default"), vals, isAdvanced))
                Case "number" : flow.Children.Add(MakeField(name, FlagKind.Number, isAdvanced:=isAdvanced))
                Case "exclusive" : extraRows.Add(MakeExclusivePair(name.Split(","c), isAdvanced))
                Case "open-file" : extraRows.Add(MakePathField(name, isSave:=False, isAdvanced:=isAdvanced))
                Case "save-file" : extraRows.Add(MakePathField(name, isSave:=True, isAdvanced:=isAdvanced))
                Case Else : flow.Children.Add(MakeField(name, FlagKind.Text, isAdvanced:=isAdvanced))
            End Select
        Next

        If flow.Children.Count > 0 Then container.Children.Add(flow)
        For Each row In extraRows
            container.Children.Add(row)
        Next
    End Sub

    Private Function MakeExclusivePair(names As String(), Optional isAdvanced As Boolean = False) As UIElement
        Dim groupName = "chk_" & _instanceId.ToString(System.Globalization.CultureInfo.InvariantCulture) & "_" & String.Join("_", names)
        Dim row As New WrapPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 2, 0, 4)
        }
        Dim defRb = WpfControlKit.MakeRadioButton(L("chk_default"), groupName, New Thickness(0, 2, 16, 2))
        AutomationProperties.SetName(defRb, "--" & String.Join(" / --", names) & ": " & L("chk_default"))
        defRb.IsChecked = True
        AddHandler defRb.Checked,
            Sub()
                If Not _suspendEvents Then UpdateAdvancedToggleCaption()
                Raise()
            End Sub
        row.Children.Add(defRb)

        Dim radios(names.Length - 1) As RadioButton
        For i = 0 To names.Length - 1
            Dim optName = names(i)
            Dim rb = WpfControlKit.MakeRadioButton("--" & optName, groupName, New Thickness(0, 2, 16, 2))
            rb.FontFamily = New FontFamily("Consolas")
            rb.ToolTip = L("chk_" & optName)
            AddHandler rb.Checked,
                Sub()
                    If Not _suspendEvents Then UpdateAdvancedToggleCaption()
                    Raise()
                End Sub
            radios(i) = rb
            row.Children.Add(rb)
        Next

        _flags.Add(New FlagControl With {
            .Name = String.Join(",", names),
            .Kind = FlagKind.ExclusivePair,
            .PairNames = names,
            .PairDefaultRadio = defRb,
            .PairRadios = radios,
            .IsAdvanced = isAdvanced
        })
        Return row
    End Function

    Private Function MakePathField(name As String, isSave As Boolean, Optional displayLabel As String = Nothing, Optional isAdvanced As Boolean = False) As UIElement
        Dim hasPlain = Not String.IsNullOrEmpty(displayLabel)
        Dim labelText = If(hasPlain, displayLabel, "--" & name)
        Dim row As New Grid() With {.Margin = New Thickness(0, 2, 0, 6)}
        row.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        row.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        row.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})

        Dim caption As New TextBlock() With {
            .Text = labelText,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 8, 0),
            .ToolTip = L("chk_" & name)
        }
        If Not hasPlain Then caption.FontFamily = New FontFamily("Consolas")
        caption.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(If(hasPlain, "TextPrimary", "TextMuted")))

        Dim box = WpfControlKit.MakeTextBox(labelText)
        box.MinWidth = 260
        box.Margin = New Thickness(0, 0, 8, 0)
        box.ToolTip = L("chk_" & name)
        AddHandler box.TextChanged,
            Sub()
                If Not _suspendEvents Then
                    UpdateReportFileVisibility()
                    UpdateAdvancedToggleCaption()
                End If
                Raise()
            End Sub

        Dim btnText = If(isSave, L("shell_btn_browse"), L("shell_btn_browse_file"))
        Dim btnGlyph = If(isSave, "action.save", "action.choose-file")
        Dim btn = WpfControlKit.MakeGlyphButton(btnText, btnGlyph, Nothing, New Thickness(0))
        btn.ToolTip = L("chk_" & name)
        AutomationProperties.SetName(btn, labelText & " " & btnText)
        AddHandler btn.Click,
            Sub()
                Dim picked = ""
                If isSave Then
                    Dim filter = DiskCommands.FileFilter("CSV / JSON", "*.csv;*.json", L("vd_filter_all"))
                    If WpfUiHelpers.SaveFile(OwnerHandle(), L("chk_" & name), filter, box.Text, picked) Then
                        box.Text = picked
                    End If
                Else
                    If WpfUiHelpers.ChooseFile(OwnerHandle(), L("chk_" & name), "", ShellSettings.TargetRole, box.Text, picked) Then
                        box.Text = picked
                    End If
                End If
            End Sub

        Grid.SetColumn(caption, 0)
        Grid.SetColumn(box, 1)
        Grid.SetColumn(btn, 2)
        row.Children.Add(caption)
        row.Children.Add(box)
        row.Children.Add(btn)

        _flags.Add(New FlagControl With {
            .Name = name,
            .Kind = If(isSave, FlagKind.SaveFile, FlagKind.OpenFile),
            .TextEditor = box,
            .IsAdvanced = isAdvanced
        })
        Return row
    End Function

    Private Function MakeBool(name As String, Optional isAdvanced As Boolean = False) As UIElement
        Dim c = WpfControlKit.MakeCheckBox("--" & name, New Thickness(0, 2, 18, 4))
        c.FontFamily = New FontFamily("Consolas")
        c.ToolTip = L("chk_" & name)
        AddHandler c.Checked,
            Sub()
                If Not _suspendEvents Then UpdateAdvancedToggleCaption()
                Raise()
            End Sub
        AddHandler c.Unchecked,
            Sub()
                If Not _suspendEvents Then UpdateAdvancedToggleCaption()
                Raise()
            End Sub
        _flags.Add(New FlagControl With {.Name = name, .Kind = FlagKind.Bool, .CheckEditor = c, .IsAdvanced = isAdvanced})
        Return c
    End Function

    Private Function MakeChoice(name As String,
                                choices As String(),
                                displayLabel As String,
                                defaultCaption As String,
                                choiceLabels As String(),
                                Optional isAdvanced As Boolean = False) As UIElement
        Dim hasPlain = Not String.IsNullOrEmpty(displayLabel)
        Dim labelText = If(hasPlain, displayLabel, "--" & name)
        Dim host As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 2, 18, 4)
        }
        Dim caption As New TextBlock() With {
            .Text = labelText,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 6, 0),
            .ToolTip = L("chk_" & name)
        }
        If Not hasPlain Then caption.FontFamily = New FontFamily("Consolas")
        caption.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(If(hasPlain, "TextPrimary", "TextMuted")))

        Dim c = WpfControlKit.MakeComboBox(labelText, editable:=False)
        c.MinWidth = If(hasPlain, 150, 136)
        c.Items.Add(If(defaultCaption, L("chk_default")))
        For i = 0 To choices.Length - 1
            Dim itemText = If(choiceLabels IsNot Nothing AndAlso i < choiceLabels.Length, choiceLabels(i), choices(i))
            c.Items.Add(itemText)
        Next
        c.SelectedIndex = 0
        c.ToolTip = L("chk_" & name)
        AddHandler c.SelectionChanged,
            Sub()
                If Not _suspendEvents Then
                    UpdateReportFileVisibility()
                    UpdateAdvancedToggleCaption()
                End If
                Raise()
            End Sub

        host.Children.Add(caption)
        host.Children.Add(c)
        _flags.Add(New FlagControl With {
            .Name = name,
            .Kind = FlagKind.Choice,
            .ComboEditor = c,
            .ChoiceValues = choices,
            .IsAdvanced = isAdvanced
        })
        Return host
    End Function

    Private Function MakeField(name As String, kind As FlagKind, Optional displayLabel As String = Nothing, Optional isAdvanced As Boolean = False) As UIElement
        Dim hasPlain = Not String.IsNullOrEmpty(displayLabel)
        Dim labelText = If(hasPlain, displayLabel, "--" & name)
        Dim host As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 2, 18, 4)
        }
        Dim caption As New TextBlock() With {
            .Text = labelText,
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 6, 0),
            .ToolTip = L("chk_" & name)
        }
        If Not hasPlain Then caption.FontFamily = New FontFamily("Consolas")
        caption.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(If(hasPlain, "TextPrimary", "TextMuted")))

        Dim box = WpfControlKit.MakeTextBox(labelText, If(kind = FlagKind.Number, 76.0, 134.0))
        box.ToolTip = L("chk_" & name)
        AddHandler box.TextChanged,
            Sub()
                UpdateNumberHighlight(name, kind, box)
                If Not _suspendEvents Then UpdateAdvancedToggleCaption()
                Raise()
            End Sub

        host.Children.Add(caption)
        host.Children.Add(box)
        _flags.Add(New FlagControl With {.Name = name, .Kind = kind, .TextEditor = box, .IsAdvanced = isAdvanced})
        Return host
    End Function

    Private Sub UpdateReportFileVisibility()
        If _reportFileRow Is Nothing Then Return
        Dim hasFormat = (_reportFlag IsNot Nothing AndAlso _reportFlag.ComboEditor IsNot Nothing AndAlso _reportFlag.ComboEditor.SelectedIndex > 0)
        Dim hasPath = (_reportFileFlag IsNot Nothing AndAlso _reportFileFlag.TextEditor IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(_reportFileFlag.TextEditor.Text))
        _reportFileRow.Visibility = If(hasFormat OrElse hasPath, Visibility.Visible, Visibility.Collapsed)
    End Sub

    Private Function CountActiveAdvancedFlags() As Integer
        Dim count = 0
        For Each f In _flags
            If Not f.IsAdvanced Then Continue For
            Select Case f.Kind
                Case FlagKind.Bool
                    If f.CheckEditor.IsChecked.GetValueOrDefault() Then count += 1
                Case FlagKind.ExclusivePair
                    For i = 0 To f.PairNames.Length - 1
                        If f.PairRadios(i).IsChecked.GetValueOrDefault() Then
                            count += 1
                            Exit For
                        End If
                    Next
                Case FlagKind.Choice
                    If f.ComboEditor.SelectedIndex > 0 Then count += 1
                Case Else
                    If Not String.IsNullOrWhiteSpace(f.TextEditor.Text) Then count += 1
            End Select
        Next
        Return count
    End Function

    Private Sub UpdateAdvancedToggleCaption()
        If _advancedToggleBtn Is Nothing Then Return
        If _advancedExpanded Then
            WpfControlKit.UpdateGlyphButtonText(_advancedToggleBtn, L("chk_advanced_hide"), "nav.collapse")
        Else
            Dim n = CountActiveAdvancedFlags()
            Dim caption = If(n > 0, Localization.Format(L("chk_advanced_show_fmt"), n), L("chk_advanced_show"))
            WpfControlKit.UpdateGlyphButtonText(_advancedToggleBtn, caption, "nav.expand")
        End If
    End Sub

    Private Sub ToggleAdvanced()
        _advancedExpanded = Not _advancedExpanded
        _advancedPanel.Visibility = If(_advancedExpanded, Visibility.Visible, Visibility.Collapsed)
        UpdateAdvancedToggleCaption()
    End Sub

    Private Function HasInvalidAdvancedNumber() As Boolean
        For Each f In _flags
            If Not f.IsAdvanced OrElse f.Kind <> FlagKind.Number Then Continue For
            Dim v = f.TextEditor.Text.Trim()
            If v <> "" AndAlso Not IsValidNumber(f.Name, v) Then Return True
        Next
        Return False
    End Function

    Private Sub UpdateNumberHighlight(name As String, kind As FlagKind, box As TextBox)
        If kind <> FlagKind.Number Then Return
        Dim v = box.Text.Trim()
        If v <> "" AndAlso Not IsValidNumber(name, v) Then
            box.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("Danger"))
        Else
            box.SetResourceReference(Control.ForegroundProperty, ThemeResources.Key("TextPrimary"))
        End If
    End Sub

    Private Sub Raise()
        If _suspendEvents Then Return
        RaiseEvent Changed()
    End Sub

    Public Function ToArgs() As List(Of String)
        Dim args As New List(Of String)()
        For Each f In _flags
            Select Case f.Kind
                Case FlagKind.Bool
                    If f.CheckEditor.IsChecked.GetValueOrDefault() Then args.Add("--" & f.Name)
                Case FlagKind.ExclusivePair
                    For i = 0 To f.PairNames.Length - 1
                        If f.PairRadios(i).IsChecked.GetValueOrDefault() Then
                            args.Add("--" & f.PairNames(i))
                            Exit For
                        End If
                    Next
                Case FlagKind.Choice
                    Dim idx = f.ComboEditor.SelectedIndex
                    If idx > 0 AndAlso f.ChoiceValues IsNot Nothing AndAlso idx - 1 < f.ChoiceValues.Length Then
                        args.Add("--" & f.Name)
                        args.Add(f.ChoiceValues(idx - 1))
                    End If
                Case Else
                    Dim v = f.TextEditor.Text.Trim()
                    If v = "" Then Continue For
                    If f.Kind = FlagKind.Number AndAlso Not IsValidNumber(f.Name, v) Then Continue For
                    args.Add("--" & f.Name)
                    args.Add(v)
            End Select
        Next
        Return args
    End Function

    Public Function HasInvalidNumber() As Boolean
        For Each f In _flags
            If f.Kind <> FlagKind.Number Then Continue For
            Dim v = f.TextEditor.Text.Trim()
            If v <> "" AndAlso Not IsValidNumber(f.Name, v) Then Return True
        Next
        Return False
    End Function

    Public Sub Reset()
        _suspendEvents = True
        For Each f In _flags
            Select Case f.Kind
                Case FlagKind.Bool : f.CheckEditor.IsChecked = False
                Case FlagKind.ExclusivePair : f.PairDefaultRadio.IsChecked = True
                Case FlagKind.Choice : f.ComboEditor.SelectedIndex = 0
                Case Else
                    f.TextEditor.Text = ""
                    UpdateNumberHighlight(f.Name, f.Kind, f.TextEditor)
            End Select
        Next
        _advancedExpanded = False
        If _advancedPanel IsNot Nothing Then _advancedPanel.Visibility = Visibility.Collapsed
        _suspendEvents = False
        UpdateReportFileVisibility()
        UpdateAdvancedToggleCaption()
        Raise()
    End Sub

    Public Function ExportValues() As Dictionary(Of String, String)
        Dim out As New Dictionary(Of String, String)(StringComparer.Ordinal)
        For Each f In _flags
            Select Case f.Kind
                Case FlagKind.Bool
                    If f.CheckEditor.IsChecked.GetValueOrDefault() Then out(f.Name) = "1"
                Case FlagKind.ExclusivePair
                    For i = 0 To f.PairNames.Length - 1
                        If f.PairRadios(i).IsChecked.GetValueOrDefault() Then
                            out(f.PairNames(i)) = "1"
                            Exit For
                        End If
                    Next
                Case FlagKind.Choice
                    If f.ComboEditor.SelectedIndex > 0 Then out(f.Name) = f.ComboEditor.SelectedIndex.ToString(System.Globalization.CultureInfo.InvariantCulture)
                Case Else
                    If f.TextEditor.Text <> "" Then out(f.Name) = f.TextEditor.Text
            End Select
        Next
        Return out
    End Function

    Public Sub ImportValues(values As Dictionary(Of String, String))
        If values Is Nothing Then Return
        _suspendEvents = True
        For Each f In _flags
            If f.Kind = FlagKind.ExclusivePair Then
                Dim selectedIdx = -1
                For i = 0 To f.PairNames.Length - 1
                    Dim rawPair As String = Nothing
                    If values.TryGetValue(f.PairNames(i), rawPair) AndAlso rawPair = "1" Then
                        selectedIdx = i
                    End If
                Next
                If selectedIdx >= 0 Then
                    f.PairRadios(selectedIdx).IsChecked = True
                Else
                    f.PairDefaultRadio.IsChecked = True
                End If
                Continue For
            End If
            Dim raw As String = Nothing
            If Not values.TryGetValue(f.Name, raw) Then Continue For
            Select Case f.Kind
                Case FlagKind.Bool
                    f.CheckEditor.IsChecked = (raw = "1")
                Case FlagKind.Choice
                    Dim idx As Integer
                    If Integer.TryParse(raw, idx) AndAlso idx >= 0 AndAlso idx < f.ComboEditor.Items.Count Then
                        f.ComboEditor.SelectedIndex = idx
                    End If
                Case Else
                    f.TextEditor.Text = raw
                    UpdateNumberHighlight(f.Name, f.Kind, f.TextEditor)
            End Select
        Next
        _suspendEvents = False
        UpdateReportFileVisibility()
        If HasInvalidAdvancedNumber() Then
            _advancedExpanded = True
            If _advancedPanel IsNot Nothing Then _advancedPanel.Visibility = Visibility.Visible
        End If
        UpdateAdvancedToggleCaption()
        Raise()
    End Sub

    Public Sub SetFlagForTest(name As String, value As String)
        For Each f In _flags
            If f.Kind = FlagKind.ExclusivePair Then
                Dim idx = Array.IndexOf(f.PairNames, name)
                If idx < 0 Then Continue For
                Dim onVal = (value = "1" OrElse String.Equals(value, "true", StringComparison.OrdinalIgnoreCase))
                If onVal Then
                    f.PairRadios(idx).IsChecked = True
                ElseIf f.PairRadios(idx).IsChecked.GetValueOrDefault() Then
                    f.PairDefaultRadio.IsChecked = True
                End If
                Exit For
            End If
            If Not String.Equals(f.Name, name, StringComparison.Ordinal) Then Continue For
            Select Case f.Kind
                Case FlagKind.Bool
                    f.CheckEditor.IsChecked = (value = "1" OrElse String.Equals(value, "true", StringComparison.OrdinalIgnoreCase))
                Case FlagKind.Choice
                    Dim matched = -1
                    If f.ChoiceValues IsNot Nothing Then
                        For i = 0 To f.ChoiceValues.Length - 1
                            If String.Equals(f.ChoiceValues(i), value, StringComparison.OrdinalIgnoreCase) Then
                                matched = i + 1
                                Exit For
                            End If
                        Next
                    End If
                    If matched < 0 Then matched = f.ComboEditor.Items.IndexOf(value)
                    If matched >= 0 Then f.ComboEditor.SelectedIndex = matched
                Case Else
                    f.TextEditor.Text = If(value, "")
            End Select
            Exit For
        Next
        UpdateReportFileVisibility()
        UpdateAdvancedToggleCaption()
    End Sub

    Friend ReadOnly Property IsAdvancedExpandedForTest As Boolean
        Get
            Return _advancedExpanded
        End Get
    End Property

    Friend Sub ToggleAdvancedForTest()
        ToggleAdvanced()
    End Sub

    Friend ReadOnly Property IsReportFileVisibleForTest As Boolean
        Get
            Return _reportFileRow IsNot Nothing AndAlso _reportFileRow.Visibility = Visibility.Visible
        End Get
    End Property

    Friend ReadOnly Property AdvancedToggleTextForTest As String
        Get
            If _advancedToggleBtn Is Nothing Then Return ""
            Return AutomationProperties.GetName(_advancedToggleBtn)
        End Get
    End Property

End Class
