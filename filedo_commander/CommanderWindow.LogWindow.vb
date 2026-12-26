Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Input

' The logs part of the window "Statistics and logs" (FILEDO-1323), on the model of ActivityLog.vb.
Partial Public NotInheritable Class CommanderWindow

    Private Sub AddLogSection(w As Window, body As Panel, title As String, lang As String)
        Dim stored = ActivityLog.ModeOf(_store.PcPart.GetString(ActivityLog.ModeSetting))
        Dim days = ActivityLog.KeepDaysOf(_store.PcPart.GetNumber(ActivityLog.KeepDaysSetting, 0))

        body.Children.Add(New TextBlock() With {.Text = TT("log.title"), .FontWeight = FontWeights.Bold, .Margin = New Thickness(0, 16, 0, 4)})
        Dim keep As New CheckBox() With {.Content = TT("log.keep"), .IsChecked = stored <> LogMode.Off, .Foreground = Role("TextPrimary")}
        ' Switched on for the first time it writes no names.
        Dim full = StatisticsChoice("log.mode.full", "logMode", stored = LogMode.Full)
        Dim basic = StatisticsChoice("log.mode.basic", "logMode", stored <> LogMode.Full)
        body.Children.Add(keep)
        For Each choice In {Tuple.Create(full, "log.mode.full.about"), Tuple.Create(basic, "log.mode.basic.about")}
            choice.Item1.Margin = New Thickness(20, 4, 0, 0)
            body.Children.Add(choice.Item1)
            body.Children.Add(New TextBlock() With {.Text = TT(choice.Item2), .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(40, 0, 0, 0),
                                                    .Foreground = Role("TextMuted")})
            AutomationProperties.SetHelpText(choice.Item1, TT(choice.Item2))
        Next

        ' The list is as tall as its rows.
        Dim list As New ListBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .MaxHeight = 220,
                                        .Margin = New Thickness(0, 8, 0, 0), .HorizontalContentAlignment = HorizontalAlignment.Stretch}
        Grid.SetIsSharedSizeScope(list, True)
        AutomationProperties.SetName(list, TT("log.files"))
        body.Children.Add(list)
        Dim empty As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 0)}
        body.Children.Add(empty)

        Dim cleanRow As New WrapPanel() With {.Margin = New Thickness(0, 8, 0, 0)}
        Dim clean As New CheckBox() With {.Content = TT("log.clean"), .IsChecked = days > 0, .Foreground = Role("TextPrimary"),
                                          .VerticalAlignment = VerticalAlignment.Center}
        Dim number As New TextBox() With {.Text = If(days > 0, days, ActivityLog.SuggestedKeepDays).ToString(CultureInfo.CurrentCulture),
                                          .MaxLength = 4, .MinWidth = 48, .Margin = New Thickness(6, 0, 6, 0), .IsEnabled = days > 0,
                                          .Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .BorderBrush = Role("Accent")}
        AutomationProperties.SetName(number, TT("log.clean") & " " & TT("log.clean.days"))
        cleanRow.Children.Add(clean)
        cleanRow.Children.Add(number)
        cleanRow.Children.Add(New TextBlock() With {.Text = TT("log.clean.days"), .VerticalAlignment = VerticalAlignment.Center})
        body.Children.Add(cleanRow)
        body.Children.Add(New TextBlock() With {.Text = TT("log.clean.when"), .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(20, 0, 0, 0),
                                                .Foreground = Role("TextMuted")})

        Dim status As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 4, 0, 0)}
        AutomationProperties.SetLiveSetting(status, AutomationLiveSetting.Polite)
        body.Children.Add(status)
        Dim open = MakeButton(TT("log.open"), AddressOf Role)
        Dim trim = MakeButton(TT("stat.trim"), AddressOf Role)
        Dim clear = MakeButton(TT("log.clear"), AddressOf Role)
        body.Children.Add(ButtonRow(open, trim, clear))

        Dim rows As New List(Of LogView.Row)()
        Dim load As Action =
            Sub()
                Log.Flush()
                rows = LogView.Rows(Log.Files(), Function(bytes) PanelCounts.SizeText(bytes, CultureInfo.CurrentCulture))
                list.Items.Clear()
                For Each one In rows
                    Dim line As New Grid()
                    line.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto, .SharedSizeGroup = "logDay"})
                    line.ColumnDefinitions.Add(New ColumnDefinition())
                    line.Children.Add(New TextBlock() With {.Text = one.Day, .Margin = New Thickness(0, 0, 16, 0)})
                    Dim size As New TextBlock() With {.Text = one.Size, .HorizontalAlignment = HorizontalAlignment.Right}
                    Grid.SetColumn(size, 1)
                    line.Children.Add(size)
                    Dim item As New ListBoxItem() With {.Content = line, .Tag = one.File}
                    AutomationProperties.SetName(item, one.ToString())
                    list.Items.Add(item)
                Next
                If rows.Count > 0 Then list.SelectedIndex = 0
                list.Visibility = If(rows.Count > 0, Visibility.Visible, Visibility.Collapsed)
                empty.Visibility = If(rows.Count > 0, Visibility.Collapsed, Visibility.Visible)
                empty.Text = LogView.EmptyReason(ActivityLog.ModeOf(_store.PcPart.GetString(ActivityLog.ModeSetting)), lang)
                full.IsEnabled = keep.IsChecked.GetValueOrDefault()
                basic.IsEnabled = keep.IsChecked.GetValueOrDefault()
                open.IsEnabled = rows.Count > 0
                trim.IsEnabled = rows.Count > 1
                clear.IsEnabled = rows.Count > 0 OrElse Log.HasCrashRecord
            End Sub

        Dim save As Action =
            Sub()
                Try
                    _store.PcPart.Save()
                    status.Text = ""
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    status.Text = TT("stat.failed")
                End Try
            End Sub

        Dim setMode As Action =
            Sub()
                _store.PcPart.SetString(ActivityLog.ModeSetting,
                                        If(keep.IsChecked <> True, "off", If(full.IsChecked = True, "full", "basic")))
                save()
                load()
            End Sub

        ' Stored when the number is left, not while it is typed; files are deleted only at a start or a new day.
        Dim setDays As Action =
            Sub()
                Dim value = 0
                If clean.IsChecked = True Then
                    value = LogView.KeepDaysFromText(number.Text, days)
                    number.Text = value.ToString(CultureInfo.CurrentCulture)
                End If
                number.IsEnabled = clean.IsChecked.GetValueOrDefault()
                If value = days Then Return
                days = value
                _store.PcPart.SetNumber(ActivityLog.KeepDaysSetting, value)
                save()
            End Sub

        Dim openChosen As Action =
            Sub()
                Dim chosen = TryCast(list.SelectedItem, ListBoxItem)
                If chosen Is Nothing Then Return
                Dim file = DirectCast(chosen.Tag, String)
                Log.Flush()
                If IO.File.Exists(file) Then TextViewerWindow.OpenFile(w, file, lang, AddressOf Role) Else load()
            End Sub

        AddHandler keep.Click, Sub() setMode()
        AddHandler full.Click, Sub() setMode()
        AddHandler basic.Click, Sub() setMode()
        AddHandler clean.Click, Sub() setDays()
        AddHandler number.LostKeyboardFocus, Sub() setDays()
        AddHandler w.Closing, Sub() setDays()
        AddHandler open.Click, Sub() openChosen()
        AddHandler list.MouseDoubleClick,
            Sub(sender, e)
                If ItemsControl.ContainerFromElement(list, TryCast(e.OriginalSource, DependencyObject)) IsNot Nothing Then openChosen()
            End Sub
        AddHandler list.KeyDown,
            Sub(sender, e)
                If e.Key <> Key.Enter Then Return
                e.Handled = True
                openChosen()
            End Sub
        AddHandler trim.Click,
            Sub()
                Dim first = AskTrimDate(w, title, LogView.TrimDays(rows))
                If first Is Nothing Then Return
                If Not ConfirmPrompt.Ask(w, title, TF("log.trim.ask", first, LogView.FilesBefore(rows, first)),
                                         TT("stat.trim.yes"), lang, AddressOf Role) Then Return
                Dim date_ = DateTime.ParseExact(first, "yyyy-MM-dd", CultureInfo.InvariantCulture)
                status.Text = If(Log.TrimBefore(date_), "", TT("stat.failed"))
                load()
            End Sub
        AddHandler clear.Click,
            Sub()
                If Not ConfirmPrompt.Ask(w, title, TT("log.clear.ask"), TT("log.clear.yes"), lang, AddressOf Role) Then Return
                status.Text = If(Log.Clear(), "", TT("stat.failed"))
                load()
            End Sub
        load()
    End Sub

End Class
