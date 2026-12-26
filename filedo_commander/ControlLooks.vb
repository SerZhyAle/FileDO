' Copyright (c) SZA. All rights reserved.

Imports System.Windows.Markup
Imports Sza.UiKit.Host

' The palette colours of the controls whose stock template paints a light surface or black words
' whatever the window's theme says (FILEDO-0907): drop-down lists, scroll bars, list headers, check
' boxes and radio buttons. FlatButtons.Dress puts these styles into every Commander window.
Friend Module ControlLooks

    Private Const Xaml As String = "
<ResourceDictionary xmlns='http://schemas.microsoft.com/winfx/2006/xaml/presentation'
                    xmlns:x='http://schemas.microsoft.com/winfx/2006/xaml'>

  <ControlTemplate x:Key='ComboFace' TargetType='ToggleButton'>
    <Border x:Name='Face' Background='{TemplateBinding Background}' BorderBrush='{TemplateBinding BorderBrush}'
            BorderThickness='{TemplateBinding BorderThickness}'>
      <Path Data='M 0 0 L 4 4 L 8 0 Z' Fill='{TemplateBinding Foreground}' HorizontalAlignment='Right'
            VerticalAlignment='Center' Margin='0,0,7,0'/>
    </Border>
  </ControlTemplate>

  <ControlTemplate x:Key='ComboText' TargetType='TextBox'>
    <ScrollViewer x:Name='PART_ContentHost' Background='Transparent' Focusable='False'/>
  </ControlTemplate>

  <Style TargetType='ComboBox'>
    <Setter Property='Background' Value='{DynamicResource Ctl.Back}'/>
    <Setter Property='Foreground' Value='{DynamicResource Ctl.Ink}'/>
    <Setter Property='BorderBrush' Value='{DynamicResource Ctl.Frame}'/>
    <Setter Property='BorderThickness' Value='1'/>
    <Setter Property='Padding' Value='4,2'/>
    <Setter Property='MinHeight' Value='22'/>
    <Setter Property='SnapsToDevicePixels' Value='True'/>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='ComboBox'>
          <Grid>
            <ToggleButton Template='{StaticResource ComboFace}' Focusable='False' ClickMode='Press'
                          x:Name='Toggle' Background='{TemplateBinding Background}'
                          BorderBrush='{TemplateBinding BorderBrush}' BorderThickness='{TemplateBinding BorderThickness}'
                          Foreground='{TemplateBinding Foreground}'
                          IsChecked='{Binding IsDropDownOpen, Mode=TwoWay, RelativeSource={RelativeSource TemplatedParent}}'/>
            <ContentPresenter x:Name='Selected' IsHitTestVisible='False' Margin='6,2,22,2' VerticalAlignment='Center'
                              Content='{TemplateBinding SelectionBoxItem}'
                              ContentTemplate='{TemplateBinding SelectionBoxItemTemplate}'
                              ContentTemplateSelector='{TemplateBinding ItemTemplateSelector}'
                              ContentStringFormat='{TemplateBinding SelectionBoxItemStringFormat}'/>
            <TextBox x:Name='PART_EditableTextBox' Template='{StaticResource ComboText}' Visibility='Collapsed'
                     Margin='3,1,20,1' VerticalAlignment='Center' Background='Transparent'
                     Foreground='{TemplateBinding Foreground}' CaretBrush='{TemplateBinding Foreground}'
                     IsReadOnly='{Binding IsReadOnly, RelativeSource={RelativeSource TemplatedParent}}'/>
            <Popup x:Name='PART_Popup' Placement='Bottom' Focusable='False' IsOpen='{TemplateBinding IsDropDownOpen}'>
              <Border Background='{DynamicResource Ctl.Raised}' BorderBrush='{DynamicResource Ctl.Frame}' BorderThickness='1'
                      TextElement.Foreground='{DynamicResource Ctl.Ink}'
                      MinWidth='{Binding ActualWidth, RelativeSource={RelativeSource TemplatedParent}}'
                      MaxHeight='{TemplateBinding MaxDropDownHeight}'>
                <ScrollViewer CanContentScroll='True'>
                  <ItemsPresenter KeyboardNavigation.DirectionalNavigation='Contained'/>
                </ScrollViewer>
              </Border>
            </Popup>
          </Grid>
          <ControlTemplate.Triggers>
            <Trigger Property='IsEditable' Value='True'>
              <Setter TargetName='PART_EditableTextBox' Property='Visibility' Value='Visible'/>
              <Setter TargetName='Selected' Property='Visibility' Value='Collapsed'/>
            </Trigger>
            <Trigger Property='IsKeyboardFocusWithin' Value='True'>
              <Setter TargetName='Toggle' Property='BorderBrush' Value='{DynamicResource Ctl.Accent}'/>
            </Trigger>
            <Trigger Property='IsEnabled' Value='False'>
              <Setter Property='Foreground' Value='{DynamicResource Ctl.Disabled}'/>
            </Trigger>
          </ControlTemplate.Triggers>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>

  <Style TargetType='ComboBoxItem'>
    <Setter Property='Foreground' Value='{DynamicResource Ctl.Ink}'/>
    <Setter Property='Padding' Value='6,2'/>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='ComboBoxItem'>
          <Border x:Name='Row' Background='Transparent' Padding='{TemplateBinding Padding}'>
            <ContentPresenter/>
          </Border>
          <ControlTemplate.Triggers>
            <Trigger Property='IsHighlighted' Value='True'>
              <Setter TargetName='Row' Property='Background' Value='{DynamicResource Ctl.Selected}'/>
              <Setter Property='Foreground' Value='{DynamicResource Ctl.SelectedInk}'/>
            </Trigger>
            <Trigger Property='IsEnabled' Value='False'>
              <Setter Property='Foreground' Value='{DynamicResource Ctl.Disabled}'/>
            </Trigger>
          </ControlTemplate.Triggers>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>

  <Style x:Key='ScrollPage' TargetType='RepeatButton'>
    <Setter Property='Focusable' Value='False'/>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='RepeatButton'>
          <Border Background='Transparent'/>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>

  <ControlTemplate x:Key='ScrollLine' TargetType='RepeatButton'>
    <Border Background='Transparent'>
      <Path Data='{TemplateBinding Tag}' Fill='{DynamicResource Ctl.Muted}' HorizontalAlignment='Center' VerticalAlignment='Center'/>
    </Border>
  </ControlTemplate>

  <Style x:Key='ScrollThumb' TargetType='Thumb'>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='Thumb'>
          <Border Background='{DynamicResource Ctl.Muted}' Margin='3'/>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>

  <ControlTemplate x:Key='ScrollUpright' TargetType='ScrollBar'>
    <Grid Background='{DynamicResource Ctl.Back}'>
      <Grid.RowDefinitions>
        <RowDefinition Height='Auto'/>
        <RowDefinition Height='*'/>
        <RowDefinition Height='Auto'/>
      </Grid.RowDefinitions>
      <RepeatButton Template='{StaticResource ScrollLine}' Tag='M 0 4 L 4 0 L 8 4 Z' Command='ScrollBar.LineUpCommand' Focusable='False' Height='{DynamicResource {x:Static SystemParameters.VerticalScrollBarButtonHeightKey}}'/>
      <Track x:Name='PART_Track' Grid.Row='1' IsDirectionReversed='True'>
        <Track.DecreaseRepeatButton><RepeatButton Style='{StaticResource ScrollPage}' Command='ScrollBar.PageUpCommand'/></Track.DecreaseRepeatButton>
        <Track.Thumb><Thumb Style='{StaticResource ScrollThumb}'/></Track.Thumb>
        <Track.IncreaseRepeatButton><RepeatButton Style='{StaticResource ScrollPage}' Command='ScrollBar.PageDownCommand'/></Track.IncreaseRepeatButton>
      </Track>
      <RepeatButton Grid.Row='2' Template='{StaticResource ScrollLine}' Tag='M 0 0 L 4 4 L 8 0 Z' Command='ScrollBar.LineDownCommand' Focusable='False' Height='{DynamicResource {x:Static SystemParameters.VerticalScrollBarButtonHeightKey}}'/>
    </Grid>
  </ControlTemplate>

  <ControlTemplate x:Key='ScrollFlat' TargetType='ScrollBar'>
    <Grid Background='{DynamicResource Ctl.Back}'>
      <Grid.ColumnDefinitions>
        <ColumnDefinition Width='Auto'/>
        <ColumnDefinition Width='*'/>
        <ColumnDefinition Width='Auto'/>
      </Grid.ColumnDefinitions>
      <RepeatButton Template='{StaticResource ScrollLine}' Tag='M 4 0 L 0 4 L 4 8 Z' Command='ScrollBar.LineLeftCommand' Focusable='False' Width='{DynamicResource {x:Static SystemParameters.HorizontalScrollBarButtonWidthKey}}'/>
      <Track x:Name='PART_Track' Grid.Column='1'>
        <Track.DecreaseRepeatButton><RepeatButton Style='{StaticResource ScrollPage}' Command='ScrollBar.PageLeftCommand'/></Track.DecreaseRepeatButton>
        <Track.Thumb><Thumb Style='{StaticResource ScrollThumb}'/></Track.Thumb>
        <Track.IncreaseRepeatButton><RepeatButton Style='{StaticResource ScrollPage}' Command='ScrollBar.PageRightCommand'/></Track.IncreaseRepeatButton>
      </Track>
      <RepeatButton Grid.Column='2' Template='{StaticResource ScrollLine}' Tag='M 0 0 L 4 4 L 0 8 Z' Command='ScrollBar.LineRightCommand' Focusable='False' Width='{DynamicResource {x:Static SystemParameters.HorizontalScrollBarButtonWidthKey}}'/>
    </Grid>
  </ControlTemplate>

  <Style TargetType='ScrollBar'>
    <Setter Property='Width' Value='{DynamicResource {x:Static SystemParameters.VerticalScrollBarWidthKey}}'/>
    <Setter Property='Template' Value='{StaticResource ScrollUpright}'/>
    <Style.Triggers>
      <Trigger Property='Orientation' Value='Horizontal'>
        <Setter Property='Width' Value='Auto'/>
        <Setter Property='Height' Value='{DynamicResource {x:Static SystemParameters.HorizontalScrollBarHeightKey}}'/>
        <Setter Property='Template' Value='{StaticResource ScrollFlat}'/>
      </Trigger>
    </Style.Triggers>
  </Style>

  <Style TargetType='GridViewColumnHeader'>
    <Setter Property='Background' Value='{DynamicResource Ctl.Raised}'/>
    <Setter Property='Foreground' Value='{DynamicResource Ctl.Ink}'/>
    <Setter Property='HorizontalContentAlignment' Value='Center'/>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='GridViewColumnHeader'>
          <Grid>
            <Border x:Name='Face' Background='{TemplateBinding Background}' BorderBrush='{DynamicResource Ctl.Frame}'
                    BorderThickness='0,0,1,1' Padding='6,3'>
              <ContentPresenter HorizontalAlignment='{TemplateBinding HorizontalContentAlignment}' VerticalAlignment='Center'/>
            </Border>
            <Thumb x:Name='PART_HeaderGripper' HorizontalAlignment='Right' Width='8' Margin='0,0,-4,0' Cursor='SizeWE'>
              <Thumb.Template>
                <ControlTemplate TargetType='Thumb'>
                  <Border Background='Transparent'/>
                </ControlTemplate>
              </Thumb.Template>
            </Thumb>
          </Grid>
          <ControlTemplate.Triggers>
            <Trigger Property='IsMouseOver' Value='True'>
              <Setter TargetName='Face' Property='Background' Value='{DynamicResource Ctl.Hot}'/>
            </Trigger>
            <Trigger Property='Role' Value='Padding'>
              <Setter TargetName='PART_HeaderGripper' Property='Visibility' Value='Collapsed'/>
            </Trigger>
          </ControlTemplate.Triggers>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>

  <Style TargetType='CheckBox'>
    <Setter Property='Foreground' Value='{DynamicResource Ctl.Ink}'/>
    <Style.Triggers>
      <Trigger Property='IsEnabled' Value='False'>
        <Setter Property='Foreground' Value='{DynamicResource Ctl.Disabled}'/>
      </Trigger>
    </Style.Triggers>
  </Style>

  <Style TargetType='RadioButton'>
    <Setter Property='Foreground' Value='{DynamicResource Ctl.Ink}'/>
    <Style.Triggers>
      <Trigger Property='IsEnabled' Value='False'>
        <Setter Property='Foreground' Value='{DynamicResource Ctl.Disabled}'/>
      </Trigger>
    </Style.Triggers>
  </Style>

  <DataTemplate x:Key='Keyed'>
    <AccessText Text='{Binding}'/>
  </DataTemplate>
</ResourceDictionary>"

    Private ReadOnly Shared_ As ResourceDictionary = DirectCast(XamlReader.Parse(Xaml), ResourceDictionary)
    Private ReadOnly Dressed As New List(Of Window)()
    Private _palette As KitPalette

    ' A button word that carries an access key: the underscore marks the letter and is not shown. The
    ' flat button template keeps underscores as they are, because folder and tab names hold them.
    Friend ReadOnly Property Keyed As DataTemplate
        Get
            Return DirectCast(Shared_("Keyed"), DataTemplate)
        End Get
    End Property

    Friend Sub Dress(window As Window)
        window.Resources.MergedDictionaries.Add(Shared_)
        Paint(window)
        Dressed.Add(window)
        AddHandler window.Closed, Sub() Dressed.Remove(window)
    End Sub

    ' The palette of the Commander window: the dialogs take the theme the window was built with.
    Friend Sub Use(palette As KitPalette)
        _palette = palette
        For Each window In Dressed
            Paint(window)
        Next
    End Sub

    Private Sub Paint(window As Window)
        If _palette Is Nothing Then _palette = ThemePalette.Build(ThemePalette.ResolveIsDark(), CommanderWindow.InHighContrast)
        Dim brush = Function(role As String) As Brush
                        Dim c As Color
                        If _palette.TryGetColor(role, c) Then Return ThemePalette.FrozenBrush(c)
                        Return ThemePalette.FallbackBrush(role)
                    End Function
        Dim set_ = window.Resources
        set_("Ctl.Back") = brush("SurfaceSunken")
        set_("Ctl.Raised") = brush("SurfaceRaised")
        set_("Ctl.Ink") = brush("TextPrimary")
        set_("Ctl.Muted") = brush("TextMuted")
        set_("Ctl.Disabled") = brush("TextDisabled")
        set_("Ctl.Frame") = brush("Border")
        set_("Ctl.Hot") = brush("ControlHover")
        set_("Ctl.Accent") = brush("Accent")
        set_("Ctl.Selected") = brush("SurfaceSelected")
        set_("Ctl.SelectedInk") = brush(If(CommanderWindow.InHighContrast, "AccentInk", "TextPrimary"))
        ' The corner between two scroll bars is painted with the system control colour.
        set_(SystemColors.ControlBrushKey) = brush("SurfaceSunken")
    End Sub

End Module
