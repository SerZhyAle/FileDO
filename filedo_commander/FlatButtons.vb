' Copyright (c) SZA. All rights reserved.

Imports System.Globalization
Imports System.Windows.Controls.Primitives
Imports System.Windows.Markup

' The one button chrome of the Commander (FILEDO-0591). The stock WPF template paints a light blue
' face under the pointer while the button keeps its ink, which was unreadable under a dark palette.
' This one paints only what the button carries; hover and press lay a veil of the button's own ink
' (a palette or scheme colour) over its own background, behind the content. In Windows high contrast
' a veil takes too much from the text, so hover and press draw a frame of that ink instead.
Friend Module FlatButtons

    Friend Const HoverVeil As Double = 0.08
    Friend Const PressedVeil As Double = 0.15

    Private Const Xaml As String = "
<ControlTemplate xmlns='http://schemas.microsoft.com/winfx/2006/xaml/presentation'
                 xmlns:x='http://schemas.microsoft.com/winfx/2006/xaml' TargetType='ButtonBase'>
  <Border x:Name='Face' Background='{TemplateBinding Background}' BorderBrush='{TemplateBinding BorderBrush}'
          BorderThickness='{TemplateBinding BorderThickness}' SnapsToDevicePixels='True'>
    <Grid>
      <Border x:Name='Veil' Background='{TemplateBinding Foreground}' Opacity='0' IsHitTestVisible='False'/>
      <Border x:Name='DefaultRing' BorderBrush='{TemplateBinding BorderBrush}' BorderThickness='0' IsHitTestVisible='False' SnapsToDevicePixels='True'/>
      <Border x:Name='Ring' BorderBrush='{TemplateBinding Foreground}' BorderThickness='0' IsHitTestVisible='False'/>
      <ContentPresenter x:Name='Content' Margin='{TemplateBinding Padding}' RecognizesAccessKey='False'
                        HorizontalAlignment='{TemplateBinding HorizontalContentAlignment}'
                        VerticalAlignment='{TemplateBinding VerticalContentAlignment}'/>
    </Grid>
  </Border>
  <ControlTemplate.Triggers>
    <Trigger Property='Button.IsDefaulted' Value='True'>
      <Setter TargetName='DefaultRing' Property='BorderThickness' Value='1'/>
    </Trigger>
    <Trigger Property='IsMouseOver' Value='True'>
      <Setter TargetName='Veil' Property='Opacity' Value='{0}'/>
      <Setter TargetName='Ring' Property='BorderThickness' Value='{2}'/>
    </Trigger>
    <Trigger Property='IsPressed' Value='True'>
      <Setter TargetName='Veil' Property='Opacity' Value='{1}'/>
      <Setter TargetName='Ring' Property='BorderThickness' Value='{3}'/>
    </Trigger>
    <Trigger Property='IsEnabled' Value='False'>
      <Setter TargetName='Content' Property='Opacity' Value='0.55'/>
    </Trigger>
  </ControlTemplate.Triggers>
</ControlTemplate>"

    ' Built once each: the lab tells a flat button by these very objects.
    Private ReadOnly Veiled As ControlTemplate = Build(HoverVeil, PressedVeil, 0, 0)
    Private ReadOnly Framed As ControlTemplate = Build(0, 0, 1, 2)

    Friend ReadOnly Property Template As ControlTemplate
        Get
            Return If(CommanderWindow.InHighContrast, Framed, Veiled)
        End Get
    End Property

    Private Function Build(hover As Double, pressed As Double, hoverRing As Integer, pressedRing As Integer) As ControlTemplate
        Return DirectCast(XamlReader.Parse(
            Xaml.Replace("{0}", hover.ToString(CultureInfo.InvariantCulture)).
                 Replace("{1}", pressed.ToString(CultureInfo.InvariantCulture)).
                 Replace("{2}", hoverRing.ToString(CultureInfo.InvariantCulture)).
                 Replace("{3}", pressedRing.ToString(CultureInfo.InvariantCulture))), ControlTemplate)
    End Function

    ' Every Button of the window that brings no style of its own. ToggleButton has no implicit style
    ' here: the theme's own controls hold toggle buttons; a Commander one takes Template directly.
    Friend Sub Dress(window As Window)
        ApplyButtonLook(window)
        ControlLooks.Dress(window)
        Dim handler As System.ComponentModel.PropertyChangedEventHandler =
            Sub(s, e)
                If e.PropertyName = NameOf(SystemParameters.HighContrast) Then
                    window.Dispatcher.BeginInvoke(Sub() ApplyButtonLook(window))
                End If
            End Sub
        AddHandler SystemParameters.StaticPropertyChanged, handler
        AddHandler window.Closed, Sub() RemoveHandler SystemParameters.StaticPropertyChanged, handler
    End Sub

    Private Sub ApplyButtonLook(window As Window)
        Dim look As New Style(GetType(Button))
        look.Setters.Add(New Setter(Control.TemplateProperty, Template))
        look.Setters.Add(New Setter(Control.HorizontalContentAlignmentProperty, HorizontalAlignment.Center))
        look.Setters.Add(New Setter(Control.VerticalContentAlignmentProperty, VerticalAlignment.Center))
        FrameInHighContrast(look)
        window.Resources(GetType(Button)) = look
    End Sub

    ' High contrast has no fill to tell a button from a word (FILEDO-0940), so at rest it gets a frame of
    ' its own ink. A style setter: a button that brings its own frame or thickness keeps it.
    Friend Sub FrameInHighContrast(look As Style)
        If Not CommanderWindow.InHighContrast Then Return
        look.Setters.Add(New Setter(Control.BorderBrushProperty,
                                    New Binding(NameOf(Control.Foreground)) With {.RelativeSource = RelativeSource.Self}))
        look.Setters.Add(New Setter(Control.BorderThicknessProperty, New Thickness(1)))
    End Sub

End Module
