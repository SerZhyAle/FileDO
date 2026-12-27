' Copyright (c) SZA. All rights reserved.

Imports System.Globalization
Imports System.Windows.Markup

' The menu bar's colours (FILEDO-0579). The stock WPF drop-down always paints a light surface, while
' its items inherit the menu bar's text colour, so under the dark theme the text was unreadable. The
' templates below take every colour from the window's palette; the menu bar and the window both hold
' them, so context menus follow the palette too.
Partial Public Class CommanderWindow

    Private Const MenuXaml As String = "
<ResourceDictionary xmlns='http://schemas.microsoft.com/winfx/2006/xaml/presentation'
                    xmlns:x='http://schemas.microsoft.com/winfx/2006/xaml'>
  <ControlTemplate x:Key='TopItem' TargetType='MenuItem'>
    <Border x:Name='Row' Background='Transparent' Padding='7,3'>
      <Grid>
        <StackPanel Orientation='Horizontal'>
          <ContentPresenter x:Name='Glyph' ContentSource='Icon' Margin='0,0,4,0' VerticalAlignment='Center'/>
          <ContentPresenter x:Name='Caption' ContentSource='Header' RecognizesAccessKey='True' VerticalAlignment='Center'/>
        </StackPanel>
        <Popup x:Name='PART_Popup' Placement='Bottom' AllowsTransparency='True' Focusable='False'
               IsOpen='{Binding IsSubmenuOpen, RelativeSource={RelativeSource TemplatedParent}}'>
          <Border Background='{DynamicResource Menu.Back}' BorderBrush='{DynamicResource Menu.Frame}' BorderThickness='1' Padding='2'>
            <ScrollViewer CanContentScroll='True' VerticalScrollBarVisibility='Auto'>
              <ItemsPresenter Grid.IsSharedSizeScope='True' KeyboardNavigation.DirectionalNavigation='Cycle'/>
            </ScrollViewer>
          </Border>
        </Popup>
      </Grid>
    </Border>
    <ControlTemplate.Triggers>
      <!-- Zero width, not Collapsed: a collapsed caption would drop its access key. -->
      <Trigger Property='Uid' Value='compact'>
        <Setter TargetName='Caption' Property='Width' Value='0'/>
        <Setter TargetName='Glyph' Property='Margin' Value='0'/>
      </Trigger>
      <!-- At the top level only the shown button bar is checked. -->
      <Trigger Property='IsChecked' Value='True'>
        <Setter TargetName='Row' Property='Background' Value='{DynamicResource Menu.Highlight}'/>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HighlightInk}'/>
      </Trigger>
      <Trigger Property='IsHighlighted' Value='True'>
        <Setter TargetName='Row' Property='Background' Value='{DynamicResource Menu.Highlight}'/>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HighlightInk}'/>
      </Trigger>
      <Trigger Property='IsEnabled' Value='False'>
        <Setter Property='Foreground' Value='{DynamicResource Menu.Disabled}'/>
      </Trigger>
    </ControlTemplate.Triggers>
  </ControlTemplate>

  <ControlTemplate x:Key='SubItem' TargetType='MenuItem'>
    <Border x:Name='Row' Background='Transparent' Padding='2,3'>
      <Grid>
        <Grid.ColumnDefinitions>
          <ColumnDefinition Width='24'/>
          <ColumnDefinition Width='*'/>
          <ColumnDefinition Width='Auto' SharedSizeGroup='Gesture'/>
          <ColumnDefinition Width='18'/>
        </Grid.ColumnDefinitions>
        <ContentPresenter x:Name='Icon' ContentSource='Icon' HorizontalAlignment='Center' VerticalAlignment='Center'/>
        <TextBlock x:Name='Check' Text='&#x2713;' Visibility='Hidden' HorizontalAlignment='Center' VerticalAlignment='Center'/>
        <ContentPresenter Grid.Column='1' ContentSource='Header' RecognizesAccessKey='True' VerticalAlignment='Center'/>
        <TextBlock Grid.Column='2' Text='{TemplateBinding InputGestureText}' Margin='24,0,0,0' VerticalAlignment='Center'/>
        <TextBlock x:Name='Arrow' Grid.Column='3' Text='&#x203A;' Visibility='Hidden' HorizontalAlignment='Center' VerticalAlignment='Center'/>
        <Popup x:Name='PART_Popup' Placement='Right' AllowsTransparency='True' Focusable='False'
               IsOpen='{Binding IsSubmenuOpen, RelativeSource={RelativeSource TemplatedParent}}'>
          <Border Background='{DynamicResource Menu.Back}' BorderBrush='{DynamicResource Menu.Frame}' BorderThickness='1' Padding='2'>
            <ScrollViewer CanContentScroll='True' VerticalScrollBarVisibility='Auto'>
              <ItemsPresenter Grid.IsSharedSizeScope='True' KeyboardNavigation.DirectionalNavigation='Cycle'/>
            </ScrollViewer>
          </Border>
        </Popup>
      </Grid>
    </Border>
    <ControlTemplate.Triggers>
      <Trigger Property='IsChecked' Value='True'>
        <Setter TargetName='Icon' Property='Visibility' Value='Hidden'/>
        <Setter TargetName='Check' Property='Visibility' Value='Visible'/>
      </Trigger>
      <Trigger Property='Role' Value='SubmenuHeader'>
        <Setter TargetName='Arrow' Property='Visibility' Value='Visible'/>
      </Trigger>
      <Trigger Property='IsHighlighted' Value='True'>
        <Setter TargetName='Row' Property='Background' Value='{DynamicResource Menu.Highlight}'/>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HighlightInk}'/>
      </Trigger>
      <Trigger Property='IsEnabled' Value='False'>
        <Setter Property='Foreground' Value='{DynamicResource Menu.Disabled}'/>
      </Trigger>
    </ControlTemplate.Triggers>
  </ControlTemplate>

  <Style TargetType='MenuItem'>
    <Setter Property='Foreground' Value='{DynamicResource Menu.Ink}'/>
    <Setter Property='Template' Value='{StaticResource SubItem}'/>
    <Style.Triggers>
      <Trigger Property='Role' Value='TopLevelHeader'>
        <Setter Property='Template' Value='{StaticResource TopItem}'/>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HeaderInk}'/>
      </Trigger>
      <Trigger Property='Role' Value='TopLevelItem'>
        <Setter Property='Template' Value='{StaticResource TopItem}'/>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HeaderInk}'/>
      </Trigger>
      <!-- The ink of a lit top-level entry must be set here: the role triggers above outrank the template's. -->
      <MultiTrigger>
        <MultiTrigger.Conditions>
          <Condition Property='Role' Value='TopLevelItem'/>
          <Condition Property='IsChecked' Value='True'/>
        </MultiTrigger.Conditions>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HighlightInk}'/>
      </MultiTrigger>
      <MultiTrigger>
        <MultiTrigger.Conditions>
          <Condition Property='Role' Value='TopLevelItem'/>
          <Condition Property='IsHighlighted' Value='True'/>
        </MultiTrigger.Conditions>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HighlightInk}'/>
      </MultiTrigger>
      <MultiTrigger>
        <MultiTrigger.Conditions>
          <Condition Property='Role' Value='TopLevelHeader'/>
          <Condition Property='IsHighlighted' Value='True'/>
        </MultiTrigger.Conditions>
        <Setter Property='Foreground' Value='{DynamicResource Menu.HighlightInk}'/>
      </MultiTrigger>
    </Style.Triggers>
  </Style>

  <Style TargetType='ContextMenu'>
    <Setter Property='Background' Value='{DynamicResource Menu.Back}'/>
    <Setter Property='BorderBrush' Value='{DynamicResource Menu.Frame}'/>
    <Setter Property='BorderThickness' Value='1'/>
    <Setter Property='Foreground' Value='{DynamicResource Menu.Ink}'/>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='ContextMenu'>
          <Border Background='{TemplateBinding Background}' BorderBrush='{TemplateBinding BorderBrush}' BorderThickness='{TemplateBinding BorderThickness}' Padding='2'>
            <ScrollViewer CanContentScroll='True' VerticalScrollBarVisibility='Auto' HorizontalScrollBarVisibility='Disabled'>
              <ItemsPresenter KeyboardNavigation.DirectionalNavigation='Cycle'/>
            </ScrollViewer>
          </Border>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>

  <Style x:Key='{x:Static MenuItem.SeparatorStyleKey}' TargetType='Separator'>
    <Setter Property='Template'>
      <Setter.Value>
        <ControlTemplate TargetType='Separator'>
          <Border Height='1' Margin='24,3,4,3' Background='{DynamicResource Menu.Frame}'/>
        </ControlTemplate>
      </Setter.Value>
    </Setter>
  </Style>
</ResourceDictionary>"

    Friend Sub StyleMenuBar()
        Dim look = DirectCast(XamlReader.Parse(MenuXaml), ResourceDictionary)
        If _look IsNot Nothing Then
            MenuBar.Background = _look.Brush("header.surface")
            MenuBar.Foreground = _look.Brush("header.text")
            look("Menu.HeaderInk") = _look.Brush("header.text")
        Else
            MenuBar.Background = Role("SurfaceRaised")
            MenuBar.Foreground = Role("TextPrimary")
            look("Menu.HeaderInk") = Role("TextPrimary")
        End If
        If UsesClassicDialogs Then
            look("Menu.Back") = _look.Brush("surface")
            look("Menu.Frame") = _look.Brush("frame")
            look("Menu.Ink") = _look.Brush("text")
            look("Menu.Disabled") = _look.Brush("hidden")
            look("Menu.Highlight") = _look.Brush("cursor.bar")
            look("Menu.HighlightInk") = _look.Brush("cursor.text")
        Else
            look("Menu.Back") = Role("SurfaceRaised")
            look("Menu.Frame") = Role("Border")
            look("Menu.Ink") = Role("TextPrimary")
            look("Menu.Disabled") = Role("TextDisabled")
            look("Menu.Highlight") = Role("SurfaceSelected")
            look("Menu.HighlightInk") = Role(If(InHighContrast, "AccentInk", "TextPrimary"))
        End If
        MenuBar.Resources = look
        ' The window takes the entries one by one for its context menus: its dictionary also holds the
        ' flat button style (FlatButtons.Dress), which replacing the dictionary would drop.
        For Each key In look.Keys
            Resources(key) = look(key)
        Next
    End Sub

    ' FILEDO-0944: every entry of the menu bar has a 16x16 picture, and the button bars are chosen there.
    Friend Const BarMenuPrefix As String = "bar:"
    Private Const MenuIconSize As Double = 16

    Private Shared ReadOnly BarMenuGlyphs As String() = {"view.grid", "system.storage", "content.apps", "action.favorite"}

    ' The drop-down menus, without the button-bar entries.
    Friend Function MenuTops() As List(Of MenuItem)
        Return MenuBar.Items.OfType(Of MenuItem)().Where(Function(m) Not IsBarMenuItem(m)).ToList()
    End Function

    Friend Function BarMenuItems() As List(Of MenuItem)
        Return MenuBar.Items.OfType(Of MenuItem)().Where(Function(m) IsBarMenuItem(m)).ToList()
    End Function

    Private Shared Function IsBarMenuItem(item As MenuItem) As Boolean
        Dim tag = TryCast(item.Tag, String)
        Return tag IsNot Nothing AndAlso tag.StartsWith(BarMenuPrefix, StringComparison.Ordinal)
    End Function

    Friend Sub SetMenuIcon(item As MenuItem, glyphId As String)
        If item Is Nothing OrElse String.IsNullOrWhiteSpace(glyphId) Then Return
        Dim glyph = BarGlyphs.Find(_store, glyphId)
        If glyph IsNot Nothing Then item.Icon = DrawGlyph(item, glyph, MenuIconSize)
    End Sub

    Friend Function MenuIconFactory(glyphId As String) As Func(Of MenuItem, Object)
        If String.IsNullOrWhiteSpace(glyphId) Then Return Nothing
        Dim glyph = BarGlyphs.Find(_store, glyphId)
        If glyph Is Nothing Then Return Nothing
        Return Function(owner As MenuItem) DrawGlyph(owner, glyph, MenuIconSize)
    End Function

    ' One menu-bar entry per button bar, the shown one checked. The entries are rebuilt only when the
    ' bars or their names changed: a click must not remove the item it came from.
    Private Sub RefreshBarMenu(choices As List(Of Tuple(Of Integer, CommandBar)))
        Dim wanted = choices.Select(Function(c) BarMenuPrefix & c.Item1 & "|" & c.Item2.DisplayName(LanguageCode)).ToList()
        Dim shown = BarMenuItems()
        If Not wanted.SequenceEqual(shown.Select(Function(m) CStr(m.Tag))) Then
            For Each old In shown
                MenuBar.Items.Remove(old)
            Next
            For i = 0 To choices.Count - 1
                Dim n = choices(i).Item1
                Dim name = choices(i).Item2.DisplayName(LanguageCode)
                Dim item As New MenuItem() With {.Header = name.Replace("_", "__"), .Tag = wanted(i)}
                System.Windows.Automation.AutomationProperties.SetName(item, name)
                SetMenuIcon(item, BarMenuGlyphs(n Mod BarMenuGlyphs.Length))
                AddHandler item.Click, Sub() SelectBar(n)
                MenuBar.Items.Add(item)
            Next
        End If
        For Each item As MenuItem In BarMenuItems()
            item.IsChecked = CStr(item.Tag).StartsWith(BarMenuPrefix & BarCategory & "|", StringComparison.Ordinal)
        Next
        FitMenuBar()
    End Sub

    ' The width the menu bar needs with every caption written out (TopItem: padding, picture, gap, text).
    Friend Function MenuFullWidth() As Double
        Dim face As New Typeface(MenuBar.FontFamily, MenuBar.FontStyle, MenuBar.FontWeight, MenuBar.FontStretch)
        Dim pixels = VisualTreeHelper.GetDpi(MenuBar).PixelsPerDip
        Dim total = 0.0
        For Each item As MenuItem In MenuBar.Items.OfType(Of MenuItem)().Where(Function(m) m.Visibility = Visibility.Visible)
            Dim caption = CStr(item.Header).Replace("__", ChrW(1)).Replace("_", "").Replace(ChrW(1), "_"c)
            Dim text As New FormattedText(caption, CultureInfo.CurrentUICulture, FlowDirection.LeftToRight,
                                          face, MenuBar.FontSize, Brushes.Black, pixels)
            total += 14 + MenuIconSize + 4 + Math.Ceiling(text.WidthIncludingTrailingWhitespace)
        Next
        Return total
    End Function

    ' Pictures only when the captions do not fit the row, so the menu never wraps to a second line.
    Friend Sub FitMenuBar()
        Dim row = TryCast(MenuBar.Parent, FrameworkElement)
        If row Is Nothing OrElse row.ActualWidth <= 0 Then Return
        Dim menuFloor = If(MenuBar.Visibility = Visibility.Visible, 120.0, 0.0)
        If TitleReadouts IsNot Nothing Then
            TitleReadouts.MaxWidth = Math.Max(0, row.ActualWidth - FileDoButton.ActualWidth - WindowButtons.ActualWidth - TitleGrip - menuFloor)
        End If
        Dim readoutsWidth = If(TitleReadouts IsNot Nothing AndAlso TitleReadouts.Visibility = Visibility.Visible, TitleReadouts.ActualWidth, 0.0)
        FitMenuBar(row.ActualWidth - FileDoButton.ActualWidth - WindowButtons.ActualWidth - readoutsWidth - TitleGrip)
    End Sub

    Friend Sub FitMenuBar(available As Double)
        Dim compact = MenuFullWidth() > available
        For Each item As MenuItem In MenuBar.Items.OfType(Of MenuItem)()
            Dim iconOnly = compact AndAlso item.Icon IsNot Nothing
            item.Uid = If(iconOnly, "compact", "")
            If IsBarMenuItem(item) Then
                Dim n = CInt(CStr(item.Tag).Substring(BarMenuPrefix.Length).Split("|"c)(0))
                item.ToolTip = WithKey(System.Windows.Automation.AutomationProperties.GetName(item),
                                       If(n = 0, "", Bindings.KeyText("bar.category." & n)))
            Else
                item.ToolTip = If(iconOnly, CStr(item.Header).Replace("_", ""), Nothing)
            End If
        Next
    End Sub

End Class
