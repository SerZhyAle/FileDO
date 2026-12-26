Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Windows.Automation

' The window "Statistics and logs" (FILEDO-1322), statistics part, on the model of UsageStatistics.vb.
' The logs part is CommanderWindow.LogWindow.vb.
Partial Public NotInheritable Class CommanderWindow

    Private Sub AttachStatisticsActions()
        AttachPanel("tool.statistics", Sub(h) ShowStatistics())
    End Sub

    Private Function StatisticsActionName(id As String) As String
        Return Actions.Find(id)?.Name(LanguageCode)
    End Function

    ' Also the button of the Settings page "History and undo", which passes its own window as the owner.
    Friend Sub ShowStatistics(Optional owner As Window = Nothing)
        CountActiveTime()
        Dim lang = LanguageCode
        Dim title = Actions.Find("tool.statistics").Name(lang)
        Dim w = ChecksumWindow(title)
        If owner IsNot Nothing Then w.Owner = owner
        w.SizeToContent = SizeToContent.Height
        w.Width = Math.Min(620, SystemParameters.WorkArea.Width * 0.9)
        w.MaxHeight = SystemParameters.WorkArea.Height * 0.9
        w.ResizeMode = ResizeMode.CanResizeWithGrip

        Dim body As New StackPanel() With {.Margin = New Thickness(12)}
        Dim mode = UsageStatistics.ModeOf(_store.PcPart.GetString(UsageStatistics.ModeSetting))
        Dim collect As New CheckBox() With {.Content = TT("stat.collect"), .IsChecked = mode <> StatisticsMode.Off, .Foreground = Role("TextPrimary")}
        Dim full = StatisticsChoice("stat.mode.full", "statMode", mode <> StatisticsMode.Basic)
        Dim basic = StatisticsChoice("stat.mode.basic", "statMode", mode = StatisticsMode.Basic)
        full.Margin = New Thickness(20, 4, 0, 0)
        basic.Margin = New Thickness(20, 2, 0, 0)
        body.Children.Add(collect)
        body.Children.Add(full)
        body.Children.Add(basic)

        Dim views As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 10, 0, 4)}
        Dim mainView = StatisticsChoice("stat.view.main", "statView", True)
        Dim detailView = StatisticsChoice("stat.view.detail", "statView", False)
        detailView.Margin = New Thickness(16, 0, 0, 0)
        views.Children.Add(mainView)
        views.Children.Add(detailView)
        body.Children.Add(views)
        AutomationProperties.SetAutomationId(collect, "help:collect")
        AutomationProperties.SetAutomationId(mainView, "help:view")

        ' The lists are as tall as their rows; the window scrolls.
        Dim lists As New StackPanel()
        Grid.SetIsSharedSizeScope(lists, True)
        body.Children.Add(lists)
        body.Children.Add(New TextBlock() With {.Text = TT("stat.privacy"), .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 0)})
        Dim status As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 4, 0, 0)}
        AutomationProperties.SetLiveSetting(status, AutomationLiveSetting.Polite)
        body.Children.Add(status)
        Dim trim = MakeButton(TT("stat.trim"), AddressOf Role)
        Dim reset = MakeButton(TT("stat.reset"), AddressOf Role)
        Dim save = MakeButton(TT("stat.save"), AddressOf Role)
        Dim close = MakeButton(TT("sum.close"), AddressOf Role)
        close.IsCancel = True
        body.Children.Add(ButtonRow(trim, reset, save))
        AddLogSection(w, body, title, lang)
        AutomationProperties.SetAutomationId(trim, "help:trim")
        AutomationProperties.SetAutomationId(reset, "help:reset")
        AutomationProperties.SetAutomationId(save, "help:save")
        body.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.Statistics, lang, AddressOf Role), close))
        w.Content = New ScrollViewer() With {.Content = body, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto}

        Dim data As UsageData = Nothing
        Dim load As Action =
            Sub()
                data = Statistics.Snapshot()
                Dim current = UsageStatistics.ModeOf(_store.PcPart.GetString(UsageStatistics.ModeSetting))
                lists.Children.Clear()
                If mainView.IsChecked = True Then
                    AddStatisticsList(lists, TT("stat.view.main"), StatisticsView.Main(data, lang), False)
                Else
                    Dim days = StatisticsView.ByDay(data, lang)
                    Dim used = StatisticsView.ByAction(data, lang, AddressOf StatisticsActionName)
                    Dim launches = StatisticsView.ByLaunch(data, lang)
                    AddStatisticsList(lists, TT("stat.byDay"), days, True)
                    AddStatisticsList(lists, TT("stat.byAction"), used, True)
                    AddStatisticsList(lists, TT("stat.byLaunch"), launches, True)
                    If days.Count = 0 OrElse used.Count = 0 Then
                        lists.Children.Add(New TextBlock() With {.Text = StatisticsView.EmptyReason(data, current, lang),
                                                                 .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 4, 0, 0)})
                    End If
                End If
                full.IsEnabled = collect.IsChecked.GetValueOrDefault()
                basic.IsEnabled = collect.IsChecked.GetValueOrDefault()
                trim.IsEnabled = data.Days.Count > 1
                reset.IsEnabled = data.Days.Count > 0
            End Sub

        Dim setMode As Action =
            Sub()
                CountActiveTime()
                _store.PcPart.SetString(UsageStatistics.ModeSetting,
                                        If(collect.IsChecked <> True, "off", If(basic.IsChecked = True, "basic", "full")))
                Try
                    _store.PcPart.Save()
                    status.Text = ""
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    status.Text = TT("stat.failed")
                End Try
                load()
            End Sub

        AddHandler collect.Click, Sub() setMode()
        AddHandler full.Click, Sub() setMode()
        AddHandler basic.Click, Sub() setMode()
        AddHandler mainView.Checked, Sub() load()
        AddHandler detailView.Checked, Sub() load()
        AddHandler trim.Click,
            Sub()
                Dim first = AskTrimDate(w, title, data.Days.Keys.Skip(1).Reverse().ToList())
                If first Is Nothing Then Return
                If Not ConfirmPrompt.Ask(w, title, TF("stat.trim.ask", first, StatisticsView.DaysBefore(data, first)),
                                         TT("stat.trim.yes"), lang, AddressOf Role) Then Return
                Dim date_ = DateTime.ParseExact(first, "yyyy-MM-dd", Globalization.CultureInfo.InvariantCulture)
                status.Text = If(Statistics.TrimBefore(date_), "", TT("stat.failed"))
                load()
            End Sub
        AddHandler reset.Click,
            Sub()
                If Not ConfirmPrompt.Ask(w, title, TT("stat.reset.ask"), TT("stat.reset.yes"), lang, AddressOf Role) Then Return
                status.Text = If(Statistics.Reset(), "", TT("stat.failed"))
                load()
            End Sub
        AddHandler save.Click,
            Sub()
                Dim dialog As New Microsoft.Win32.SaveFileDialog() With {.FileName = "filedo-statistics.txt", .DefaultExt = ".txt", .Filter = "*.txt|*.txt"}
                If Not dialog.ShowDialog(w).GetValueOrDefault() Then Return
                Try
                    File.WriteAllText(dialog.FileName,
                                      StatisticsView.SavedText(data, lang, SettingsPageAbout.BuildStamp(), Environment.OSVersion.VersionString,
                                                               AddressOf StatisticsActionName), New UTF8Encoding(True))
                    status.Text = TT("stat.saved")
                Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                    status.Text = TT("stat.failed")
                End Try
            End Sub
        AddHandler close.Click, Sub() w.Close()
        load()
        w.ShowDialog()
    End Sub

    Private Function StatisticsChoice(key As String, group As String, chosen As Boolean) As RadioButton
        Return New RadioButton() With {.Content = TT(key), .GroupName = group, .IsChecked = chosen, .Foreground = Role("TextPrimary")}
    End Function

    Private Sub AddStatisticsList(into As Panel, caption As String, rows As List(Of StatisticsView.Row), titled As Boolean)
        If rows.Count = 0 Then Return
        If titled Then into.Children.Add(New TextBlock() With {.Text = caption, .FontWeight = FontWeights.Bold, .Margin = New Thickness(0, 6, 0, 2)})
        Dim list As New ListBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .MaxHeight = 280,
                                        .HorizontalContentAlignment = HorizontalAlignment.Stretch}
        AutomationProperties.SetName(list, caption)
        For Each one In rows
            Dim line As New Grid()
            line.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto, .SharedSizeGroup = "statLabel"})
            line.ColumnDefinitions.Add(New ColumnDefinition())
            line.Children.Add(New TextBlock() With {.Text = one.Label, .Margin = New Thickness(0, 0, 16, 0), .MaxWidth = 300,
                                                    .TextWrapping = TextWrapping.Wrap})
            Dim value As New TextBlock() With {.Text = one.Value, .TextWrapping = TextWrapping.Wrap}
            Grid.SetColumn(value, 1)
            line.Children.Add(value)
            Dim item As New ListBoxItem() With {.Content = line}
            AutomationProperties.SetName(item, one.ToString())
            list.Items.Add(item)
        Next
        ScrollViewer.SetHorizontalScrollBarVisibility(list, ScrollBarVisibility.Disabled)
        into.Children.Add(list)
    End Sub

    ' The date picker: the days that were counted, newest first; the oldest has nothing before it.
    Private Function AskTrimDate(owner As Window, title As String, days As List(Of String)) As String
        If days.Count = 0 Then Return Nothing
        Dim w = ChecksumWindow(title)
        w.Owner = owner
        Dim body As New StackPanel() With {.Margin = New Thickness(12), .MinWidth = 260}
        body.Children.Add(New TextBlock() With {.Text = TT("stat.trim.pick"), .Margin = New Thickness(0, 0, 0, 4)})
        Dim list As New ListBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .MaxHeight = 280}
        AutomationProperties.SetName(list, TT("stat.trim.pick"))
        For Each counted In days
            list.Items.Add(counted)
        Next
        list.SelectedIndex = 0
        body.Children.Add(list)
        Dim ok = MakeButton(TT("stat.ok"), AddressOf Role)
        ok.IsDefault = True
        Dim cancel = MakeButton(TT("hed.cancel"), AddressOf Role)
        cancel.IsCancel = True
        AddHandler ok.Click, Sub() w.DialogResult = True
        body.Children.Add(ButtonRow(ok, cancel))
        w.Content = body
        AddHandler w.ContentRendered, Sub() list.Focus()
        Return If(w.ShowDialog() = True, TryCast(list.SelectedItem, String), Nothing)
    End Function

End Class
