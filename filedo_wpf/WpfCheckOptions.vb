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

    ' FileDO's own two control templates (ControlStyles.xaml). Every other control takes a Kit.* style: a stock
    ' WPF template paints its own light-theme colours, so its text is lost on the dark theme.
    Private ReadOnly OwnStyles As New Lazy(Of ResourceDictionary)(
        Function() New ResourceDictionary() With {
            .Source = New Uri("/filedo_win;component/ControlStyles.xaml", UriKind.Relative)
        })

    Public Sub ApplyKitStyle(ctrl As FrameworkElement, styleKey As String)
        ctrl.SetResourceReference(FrameworkElement.StyleProperty, styleKey)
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
        WpfControlKit.ApplyKitStyle(PasswordBox, "Kit.PasswordBox")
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
    End Enum

    Private NotInheritable Class FlagControl
        Public Property Name As String
        Public Property Kind As FlagKind
        Public Property CheckEditor As CheckBox
        Public Property ComboEditor As ComboBox
        Public Property TextEditor As TextBox
    End Class

    Private Shared ReadOnly DecimalOptions As String() = {
        "min-mb", "max-mb", "max-seconds", "threshold", "warmup", "warmup-idle",
        "ewma-alpha", "ewma-high-frac", "ewma-low-frac"}

    Private Shared Function IsValidNumber(name As String, value As String) As Boolean
        If Array.IndexOf(DecimalOptions, name) >= 0 Then Return WpfUiHelpers.IsDecimalNumber(value)
        If value.Length > 1 AndAlso value(0) = "0"c Then Return False
        Return WpfUiHelpers.IsWholeNumber(value)
    End Function

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _flags As New List(Of FlagControl)()
    Private _suspendEvents As Boolean = False

    Public Sub New()
        _dict = Localization.GetDict(ShellSettings.Language())
        Orientation = Orientation.Vertical
        Margin = New Thickness(0, 6, 0, 0)
        UseLayoutRounding = True
        BuildContent()
    End Sub

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return key
    End Function

    Private Sub BuildContent()
        Dim notice = WpfControlKit.MakeLabel(L("chk_panel_hint"), "TextMuted")
        notice.Margin = New Thickness(0, 0, 0, 6)
        Children.Add(notice)

        BuildGroup("chk_group_scope", New String() {
            "min-mb|number", "max-mb|number", "include-ext|text", "exclude-ext|text",
            "max-files|number", "max-seconds|number", "good-list|text"
        })

        BuildGroup("chk_group_reading", New String() {
            "mode|choice|quick,balanced,deep", "threshold|number", "warmup|number",
            "warmup-idle|number", "workers|number", "buf-kb|number",
            "balanced-min-mb|number", "single-reader|choice|auto,on,off"
        })

        BuildGroup("chk_group_pacing", New String() {
            "hdd-sleep-ms|number", "max-sleep-ms|number", "sleep-step-ms|number",
            "ewma-alpha|number", "ewma-high-frac|number", "ewma-low-frac|number"
        })

        BuildGroup("chk_group_run", New String() {
            "precount|bool", "no-precount|bool", "dry-run|bool", "resume|bool",
            "verbose|bool", "quiet|bool", "report|choice|csv,json", "report-file|text"
        })
    End Sub

    Private Sub BuildGroup(titleKey As String, specs As String())
        Dim head = WpfControlKit.MakeLabel(L(titleKey), "TextPrimary", bold:=True)
        head.Margin = New Thickness(0, 8, 0, 4)
        Children.Add(head)

        Dim flow As New WrapPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 0, 0, 4)
        }

        For Each spec In specs
            Dim parts = spec.Split("|"c)
            Dim name = parts(0)
            Select Case parts(1)
                Case "bool" : flow.Children.Add(MakeBool(name))
                Case "choice" : flow.Children.Add(MakeChoice(name, parts(2).Split(","c)))
                Case "number" : flow.Children.Add(MakeField(name, FlagKind.Number))
                Case Else : flow.Children.Add(MakeField(name, FlagKind.Text))
            End Select
        Next

        Children.Add(flow)
    End Sub

    Private Function MakeBool(name As String) As UIElement
        Dim c = WpfControlKit.MakeCheckBox("--" & name, New Thickness(0, 2, 18, 4))
        c.FontFamily = New FontFamily("Consolas")
        c.ToolTip = L("chk_" & name)
        AddHandler c.Checked, Sub() Raise()
        AddHandler c.Unchecked, Sub() Raise()
        _flags.Add(New FlagControl With {.Name = name, .Kind = FlagKind.Bool, .CheckEditor = c})
        Return c
    End Function

    Private Function MakeChoice(name As String, choices As String()) As UIElement
        Dim host As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 2, 18, 4)
        }
        Dim caption As New TextBlock() With {
            .Text = "--" & name,
            .FontFamily = New FontFamily("Consolas"),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 6, 0),
            .ToolTip = L("chk_" & name)
        }
        caption.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextMuted"))

        Dim c = WpfControlKit.MakeComboBox("--" & name, editable:=False)
        c.MinWidth = 136
        c.Items.Add(L("chk_default"))
        For Each ch In choices
            c.Items.Add(ch)
        Next
        c.SelectedIndex = 0
        c.ToolTip = L("chk_" & name)
        AddHandler c.SelectionChanged, Sub() Raise()

        host.Children.Add(caption)
        host.Children.Add(c)
        _flags.Add(New FlagControl With {.Name = name, .Kind = FlagKind.Choice, .ComboEditor = c})
        Return host
    End Function

    Private Function MakeField(name As String, kind As FlagKind) As UIElement
        Dim host As New StackPanel() With {
            .Orientation = Orientation.Horizontal,
            .Margin = New Thickness(0, 2, 18, 4)
        }
        Dim caption As New TextBlock() With {
            .Text = "--" & name,
            .FontFamily = New FontFamily("Consolas"),
            .VerticalAlignment = VerticalAlignment.Center,
            .Margin = New Thickness(0, 0, 6, 0),
            .ToolTip = L("chk_" & name)
        }
        caption.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextMuted"))

        Dim box = WpfControlKit.MakeTextBox("--" & name, If(kind = FlagKind.Number, 76.0, 134.0))
        box.ToolTip = L("chk_" & name)
        AddHandler box.TextChanged,
            Sub()
                UpdateNumberHighlight(name, kind, box)
                Raise()
            End Sub

        host.Children.Add(caption)
        host.Children.Add(box)
        _flags.Add(New FlagControl With {.Name = name, .Kind = kind, .TextEditor = box})
        Return host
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
                Case FlagKind.Choice
                    If f.ComboEditor.SelectedIndex > 0 AndAlso f.ComboEditor.SelectedItem IsNot Nothing Then
                        args.Add("--" & f.Name)
                        args.Add(f.ComboEditor.SelectedItem.ToString())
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
                Case FlagKind.Choice : f.ComboEditor.SelectedIndex = 0
                Case Else
                    f.TextEditor.Text = ""
                    UpdateNumberHighlight(f.Name, f.Kind, f.TextEditor)
            End Select
        Next
        _suspendEvents = False
        Raise()
    End Sub

    Public Function ExportValues() As Dictionary(Of String, String)
        Dim out As New Dictionary(Of String, String)(StringComparer.Ordinal)
        For Each f In _flags
            Select Case f.Kind
                Case FlagKind.Bool
                    If f.CheckEditor.IsChecked.GetValueOrDefault() Then out(f.Name) = "1"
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
        Raise()
    End Sub

    Public Sub SetFlagForTest(name As String, value As String)
        For Each f In _flags
            If Not String.Equals(f.Name, name, StringComparison.Ordinal) Then Continue For
            Select Case f.Kind
                Case FlagKind.Bool
                    f.CheckEditor.IsChecked = (value = "1" OrElse String.Equals(value, "true", StringComparison.OrdinalIgnoreCase))
                Case FlagKind.Choice
                    Dim idx = f.ComboEditor.Items.IndexOf(value)
                    If idx >= 0 Then f.ComboEditor.SelectedIndex = idx
                Case Else
                    f.TextEditor.Text = If(value, "")
            End Select
            Exit For
        Next
    End Sub

End Class
