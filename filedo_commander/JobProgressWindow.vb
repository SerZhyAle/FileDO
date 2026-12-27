Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation
Imports System.Windows.Threading

' The progress of one copy or move job (FILEDO-1641): the total on top, one row per file below. Non-modal, one
' window per job; closing it leaves the job running, Stop does what the strip's stop does. It reads what the
' strip's beat already read (Feed.Find) and repaints each second.
Public NotInheritable Class JobProgressWindow

    Private Shared ReadOnly Open As New Dictionary(Of String, Window)(StringComparer.OrdinalIgnoreCase)

    ' Whether a job has this window to offer: a copy or move, or any job whose producer names files.
    Friend Shared Function Offered(job As StripJob) As Boolean
        If job.Files.Reported Then Return True
        Select Case If(job.Verb, "").ToLowerInvariant()
            Case "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy", "move"
                Return True
            Case Else
                Return False
        End Select
    End Function

    ' FILEDO-1642: how long a job runs before the window opens by itself, and how long it stays after a clean end.
    Friend Shared ReadOnly OpenAfter As TimeSpan = TimeSpan.FromSeconds(1)
    Friend Shared ReadOnly CloseAfter As TimeSpan = TimeSpan.FromSeconds(2)

    ' Whether the window opens by itself: the setting is on and a copy or move the person started with Start still runs.
    Friend Shared Function OpensByItself(settingOn As Boolean, place As JobPlace, kind As RunKind, stillRuns As Boolean) As Boolean
        Return settingOn AndAlso stillRuns AndAlso place = JobPlace.Start AndAlso (kind = RunKind.Copy OrElse kind = RunKind.Move)
    End Function

    ' Whether a window that opened by itself closes itself: the job ended and left nothing to look at.
    Friend Shared Function ClosesByItself(job As StripJob) As Boolean
        Return job.Ended AndAlso job.State = StripState.Done AndAlso job.Problems.Count = 0 AndAlso
               job.FailedList = "" AndAlso job.ClashList = ""
    End Function

    ' byItself: opened without being asked, so it takes no focus and closes after a clean end.
    Public Shared Sub Show(owner As CommanderWindow, job As StripJob, Optional byItself As Boolean = False)
        Dim existing As Window = Nothing
        If Open.TryGetValue(job.RunId, existing) Then
            If byItself Then Return
            If existing.WindowState = WindowState.Minimized Then existing.WindowState = WindowState.Normal
            existing.Activate()
            Return
        End If
        Dim w = Build(owner, job, byItself)
        Dim id = job.RunId
        Open(id) = w
        AddHandler w.Closed, Sub() Open.Remove(id)
        w.Show()
    End Sub

    Friend Shared Function Build(owner As CommanderWindow, job As StripJob, Optional byItself As Boolean = False) As Window
        Dim lang = owner.LanguageCode
        Dim culture = CommanderWindow.CultureFor(lang)
        Dim role As Func(Of String, Brush) = AddressOf owner.Role
        Dim T = Function(k As String) CommanderText.T(k, lang)
        Dim w = MakeWindow(T("jobprog.title"), role)
        If owner.IsVisible Then w.Owner = owner
        w.FontFamily = owner.FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(760, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(520, SystemParameters.WorkArea.Height * 0.7)
        w.ShowActivated = Not byItself

        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim close = MakeButton(T("info.close"), role)
        close.IsCancel = True
        AddHandler close.Click, Sub() w.Close()
        Dim stopButton = MakeButton(T("strip.menu.stop"), role)
        AddHandler stopButton.Click, Sub() owner.StopStripJob(job)
        Dim buttons = ButtonRow(stopButton, close)
        buttons.Children.Insert(0, CommanderHelp.DialogHelp(w, CommanderHelpContent.JobProgress, lang, role))
        DockPanel.SetDock(buttons, Dock.Bottom)
        layout.Children.Add(buttons)

        Dim openByItself As New CheckBox() With {.Content = T("row.jobs.progressWindow"), .Foreground = role("TextPrimary"),
                                                 .IsChecked = owner.ProgressWindowOn(), .Margin = New Thickness(0, 8, 0, 0)}
        AddHandler openByItself.Click, Sub() owner.SetOperationFlag(JobSettings.ProgressWindowSetting, openByItself.IsChecked.GetValueOrDefault())
        DockPanel.SetDock(openByItself, Dock.Bottom)
        layout.Children.Add(openByItself)

        Dim head As New StackPanel()
        Dim what = TextLine(role, "TextPrimary")
        what.TextTrimming = TextTrimming.CharacterEllipsis
        Dim bar = Meter(role, 14)
        AutomationProperties.SetName(bar, T("jobprog.total"))
        Dim totals = TextLine(role, "TextPrimary")
        totals.TextWrapping = TextWrapping.Wrap
        Dim note = TextLine(role, "TextSecondary")
        note.TextWrapping = TextWrapping.Wrap
        For Each part In New FrameworkElement() {what, bar, totals, note}
            head.Children.Add(part)
        Next
        DockPanel.SetDock(head, Dock.Top)
        layout.Children.Add(head)

        Dim list As New ListBox() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
                                        .BorderBrush = role("Border"), .HorizontalContentAlignment = HorizontalAlignment.Stretch,
                                        .Margin = New Thickness(0, 6, 0, 0)}
        ScrollViewer.SetHorizontalScrollBarVisibility(list, ScrollBarVisibility.Disabled)
        AutomationProperties.SetName(list, T("jobprog.files.list"))
        layout.Children.Add(list)
        w.Content = layout

        Dim closing As DispatcherTimer = Nothing
        If byItself Then
            closing = New DispatcherTimer(DispatcherPriority.Background, w.Dispatcher) With {.Interval = CloseAfter}
            AddHandler closing.Tick, Sub()
                                         closing.Stop()
                                         If ClosesByItself(job) Then w.Close()
                                     End Sub
            AddHandler w.Closed, Sub() closing.Stop()
        End If

        Dim fill = Sub()
                       openByItself.IsChecked = owner.ProgressWindowOn()
                       If closing IsNot Nothing AndAlso Not closing.IsEnabled AndAlso ClosesByItself(job) Then closing.Start()
                       what.Text = owner.StripWhat(job) & "  -  " & owner.StateWord(job)
                       bar.IsIndeterminate = job.Percent < 0 AndAlso job.State = StripState.Running
                       bar.Value = Math.Max(0, job.Percent)
                       totals.Text = TotalText(job, lang)
                       stopButton.IsEnabled = Not job.Ended
                       Dim rows = job.Files.Rows(job.Ended)
                       While list.Items.Count > rows.Count
                           list.Items.RemoveAt(list.Items.Count - 1)
                       End While
                       While list.Items.Count < rows.Count
                           list.Items.Add(NewRow(role))
                       End While
                       For i = 0 To rows.Count - 1
                           PaintRow(DirectCast(list.Items(i), ListBoxItem), rows(i), lang, culture)
                       Next
                       Dim notListed = job.Files.NotListed(job.TotalItems, rows.Count)
                       If Not job.Files.Reported Then
                           note.Text = T("jobprog.noFiles")
                       ElseIf notListed > 0 Then
                           note.Text = String.Format(culture, T("jobprog.notListed"), notListed)
                       Else
                           note.Text = ""
                       End If
                       note.Visibility = If(note.Text = "", Visibility.Collapsed, Visibility.Visible)
                   End Sub
        fill()
        Dim timer As New DispatcherTimer(DispatcherPriority.Background, w.Dispatcher) With {.Interval = TimeSpan.FromSeconds(1)}
        AddHandler timer.Tick, Sub()
                                   Dim fresh = owner.Feed.Find(job.RunId)
                                   If fresh IsNot Nothing Then job = fresh
                                   fill()
                               End Sub
        AddHandler w.Loaded, Sub()
                                 timer.Start()
                                 ' Focusing the list would activate a window that opened by itself.
                                 If Not byItself Then list.Focus()
                             End Sub
        AddHandler w.Closed, Sub() timer.Stop()
        Return w
    End Function

    ' Percent, files done of total, bytes, speed and time left - whatever the job reports.
    Friend Shared Function TotalText(job As StripJob, lang As String) As String
        Dim culture = CommanderWindow.CultureFor(lang)
        Dim parts As New List(Of String)()
        If job.Percent >= 0 Then parts.Add(job.Percent.ToString(culture) & "%")
        If job.TotalItems > 0 Then parts.Add(String.Format(culture, CommanderText.T("jobprog.files", lang), job.DoneItems, job.TotalItems))
        If job.TotalBytes > 0 Then parts.Add(SizeText(job.DoneBytes, culture) & " / " & SizeText(job.TotalBytes, culture))
        If job.SpeedBps > 0 AndAlso Not job.Ended Then parts.Add(CommanderWindow.SpeedText(job.SpeedBps, culture))
        If job.SecondsLeft >= 0 AndAlso Not job.Ended Then
            parts.Add(String.Format(culture, CommanderText.T("strip.left", lang), CommanderWindow.ClockText(TimeSpan.FromSeconds(job.SecondsLeft))))
        End If
        Return String.Join("  -  ", parts)
    End Function

    Private Shared Function SizeText(bytes As Long, culture As CultureInfo) As String
        Return CommanderWindow.SpeedText(bytes, culture).Replace("/s", "")
    End Function

    Private Shared Function TextLine(role As Func(Of String, Brush), ink As String) As TextBlock
        Return New TextBlock() With {.Foreground = role(ink), .Margin = New Thickness(0, 0, 0, 4)}
    End Function

    Private Shared Function Meter(role As Func(Of String, Brush), height As Double) As ProgressBar
        Return New ProgressBar() With {.Maximum = 100, .Height = height, .Margin = New Thickness(0, 0, 0, 4),
                                       .Foreground = role("Accent"), .Background = role("SurfaceSunken"), .BorderBrush = role("Border")}
    End Function

    ' name | size | bar | percent | state
    Private Shared Function NewRow(role As Func(Of String, Brush)) As ListBoxItem
        Dim grid As New Grid()
        For Each width In {New GridLength(1, GridUnitType.Star), New GridLength(90), New GridLength(120), New GridLength(48), New GridLength(90)}
            grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = width})
        Next
        Dim cells As FrameworkElement() = {New TextBlock() With {.TextTrimming = TextTrimming.CharacterEllipsis},
                                           New TextBlock() With {.TextAlignment = TextAlignment.Right},
                                           Meter(role, 10),
                                           New TextBlock() With {.TextAlignment = TextAlignment.Right},
                                           New TextBlock() With {.TextTrimming = TextTrimming.CharacterEllipsis}}
        For i = 0 To cells.Length - 1
            cells(i).Margin = New Thickness(3, 0, 3, 0)
            cells(i).VerticalAlignment = VerticalAlignment.Center
            System.Windows.Controls.Grid.SetColumn(cells(i), i)
            grid.Children.Add(cells(i))
        Next
        Return New ListBoxItem() With {.Content = grid, .HorizontalContentAlignment = HorizontalAlignment.Stretch}
    End Function

    Private Shared Sub PaintRow(item As ListBoxItem, row As JobFileRow, lang As String, culture As CultureInfo)
        Dim cells = DirectCast(item.Content, Grid).Children
        Dim size = If(row.TotalBytes > 0, SizeText(row.TotalBytes, culture), "")
        Dim percent = If(row.Percent >= 0, row.Percent.ToString(culture) & "%", "")
        Dim state = If(row.State = "", "", CommanderText.T("jobprog.state." & row.State, lang))
        Dim name = DirectCast(cells(0), TextBlock)
        name.Text = row.Name
        name.ToolTip = row.Name
        DirectCast(cells(1), TextBlock).Text = size
        Dim bar = DirectCast(cells(2), ProgressBar)
        bar.Value = Math.Max(0, row.Percent)
        bar.Visibility = If(row.Percent >= 0, Visibility.Visible, Visibility.Hidden)
        DirectCast(cells(3), TextBlock).Text = percent
        DirectCast(cells(4), TextBlock).Text = state
        AutomationProperties.SetName(item, String.Join(", ", {row.Name, size, percent, state}.Where(Function(s) s <> "")))
    End Sub
End Class
