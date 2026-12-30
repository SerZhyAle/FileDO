Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation

' FILEDO-0686: session-only pack settings. Password is returned to the caller but never rendered
' in a job description, persisted, or included in a command argument.
Friend NotInheritable Class ArchivePackSubmission
    Friend Property Destination As String
    Friend Property Options As ArchivePackOptions
    Friend Property Choice As JobChoice
    ' The originals go to the Recycle Bin once the archive is written and read back (FILEDO-1080).
    Friend Property DeleteSources As Boolean
End Class

Friend NotInheritable Class ArchivePackDialog
    Private Sub New()
    End Sub

    Friend Shared Function SwitchExtension(path As String, format As String) As String
        If String.IsNullOrWhiteSpace(path) Then Return If(path, "")
        Dim targetExt = If(String.Equals(format, "7z", StringComparison.OrdinalIgnoreCase), ".7z", ".zip")
        Dim trimmed = path.TrimEnd()
        If trimmed.EndsWith(".zip", StringComparison.OrdinalIgnoreCase) Then
            Return trimmed.Substring(0, trimmed.Length - 4) & targetExt
        End If
        If trimmed.EndsWith(".7z", StringComparison.OrdinalIgnoreCase) Then
            Return trimmed.Substring(0, trimmed.Length - 3) & targetExt
        End If
        Return path
    End Function

    Friend Shared Function ValidateSubmission(destination As String, format As String, compressionIndex As Integer,
                                              volumeMiBText As String, password As String, choice As JobChoice,
                                              sevenZipAvailable As Boolean, ByRef options As ArchivePackOptions,
                                              ByRef errorKey As String) As Boolean
        options = Nothing
        errorKey = ""
        If String.IsNullOrWhiteSpace(destination) Then
            errorKey = "arc.pack.emptyDestination"
            Return False
        End If
        If choice Is Nothing Then
            errorKey = "arc.pack.invalid"
            Return False
        End If
        Dim fmt = If(format, "").Trim().TrimStart("."c).ToLowerInvariant()
        Dim volumeBytes As Long = 0
        Dim volumeTrimmed = If(volumeMiBText, "").Trim()
        If volumeTrimmed.Length > 0 Then
            If fmt <> "7z" Then
                errorKey = "arc.pack.invalid"
                Return False
            End If
            Dim mib As Long
            If Not Long.TryParse(volumeTrimmed, NumberStyles.None, CultureInfo.InvariantCulture, mib) OrElse mib < 1 OrElse mib > Long.MaxValue \ 1048576L Then
                errorKey = "arc.pack.invalid"
                Return False
            End If
            volumeBytes = mib * 1048576L
        End If
        Dim candidate As New ArchivePackOptions() With {
            .Format = fmt,
            .Compression = compressionIndex,
            .Password = If(String.IsNullOrEmpty(password), Nothing, password),
            .VolumeBytes = volumeBytes}
        Dim decision = ArchivePackRoutes.Resolve(candidate, sevenZipAvailable)
        If Not decision.Accepted Then
            errorKey = If(decision.Reason = "7zip-unavailable", "arc.pack.unavailable", "arc.pack.invalid")
            Return False
        End If
        If decision.Route = ArchivePackRoute.SevenZip AndAlso choice.Place = JobPlace.Queue Then
            errorKey = "arc.pack.noQueue"
            Return False
        End If
        options = candidate
        Return True
    End Function

    ' move: whether "delete the originals" is ticked when the window opens (the "pack and move" command).
    Friend Shared Function Ask(owner As Window, items As String, initial As String, move As Boolean,
                               queues As IList(Of String), lang As String, role As Func(Of String, Brush),
                               sevenZipAvailable As Boolean, Optional startSeven As Boolean = False,
                               Optional inBackground As Boolean = True) As ArchivePackSubmission
        Dim form = Build(owner, items, initial, move, queues, lang, role, sevenZipAvailable, startSeven, inBackground)
        If form.Window.ShowDialog() <> True Then Return Nothing
        Return form.Submission
    End Function

    Friend NotInheritable Class PackForm
        Friend Property Window As Window
        Friend Property Destination As TextBox
        Friend Property Format As ComboBox
        Friend Property DeleteSources As CheckBox
        ' The settings only 7-Zip has: shown when its format is chosen (FILEDO-1080).
        Friend ReadOnly Property SevenZipOnly As New List(Of FrameworkElement)()
        Friend Property Submission As ArchivePackSubmission
    End Class

    Friend Shared Function Build(owner As Window, items As String, initial As String, move As Boolean,
                                 queues As IList(Of String), lang As String, role As Func(Of String, Brush),
                                 sevenZipAvailable As Boolean, Optional startSeven As Boolean = False,
                                 Optional inBackground As Boolean = True) As PackForm
        Dim form As New PackForm()
        Dim window = MakeWindow(DevicePlace.SanitizeText(String.Format(CultureInfo.CurrentCulture, CommanderText.T("arc.pack.title", lang), items), lang), role)
        form.Window = window
        If owner IsNot Nothing Then
            window.Owner = owner
            window.FontFamily = owner.FontFamily
        End If
        Dim helpButton = CommanderHelp.DialogHelp(window, CommanderHelpContent.ArchivePack, lang, role)
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim table As New Grid()
        table.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        table.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        stack.Children.Add(table)

        Dim destination = New TextBox() With {.Text = DevicePlace.DisplayPath(If(initial, ""), lang), .MinWidth = 420,
            .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        form.Destination = destination
        AddRow(table, CommanderText.T("arc.pack.to", lang), destination, role)

        Dim format = New ComboBox()
        form.Format = format
        format.Items.Add(CommanderText.T("arc.pack.zip", lang))
        If sevenZipAvailable Then format.Items.Add(CommanderText.T("arc.pack.7z", lang))
        format.SelectedIndex = If(sevenZipAvailable AndAlso startSeven, 1, 0)
        ' One format is no choice: without 7-Zip the row is left out.
        If sevenZipAvailable Then AddRow(table, CommanderText.T("arc.pack.format", lang), format, role)

        Dim compression = New ComboBox()
        For level = 0 To 9
            Dim word = If(level = 0 OrElse level = 1 OrElse level = 5 OrElse level = 9,
                          " - " & CommanderText.T("arc.pack.level" & level.ToString(CultureInfo.InvariantCulture), lang), "")
            compression.Items.Add(level.ToString(CultureInfo.InvariantCulture) & word)
        Next
        ' 7z starts at the highest level (FILEDO-0385 section 3 item 1).
        compression.SelectedIndex = 9
        form.SevenZipOnly.AddRange(AddRow(table, CommanderText.T("arc.pack.compression", lang), compression, role))

        Dim volumes = New TextBox() With {.Background = role("SurfaceSunken"),
            .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        form.SevenZipOnly.AddRange(AddRow(table, CommanderText.T("arc.pack.volumes", lang), volumes, role))

        Dim password = New PasswordBox() With {.Background = role("SurfaceSunken"),
            .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        form.SevenZipOnly.AddRange(AddRow(table, CommanderText.T("arc.pack.password", lang), password, role))

        Dim deleteSources As New CheckBox() With {.Content = CommanderText.T("arc.pack.delete", lang), .IsChecked = move,
            .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 10, 0, 0)}
        form.DeleteSources = deleteSources
        stack.Children.Add(deleteSources)

        Dim errorNotice = New TextBlock() With {.Foreground = role("Danger"), .Margin = New Thickness(0, 8, 0, 0),
            .MaxWidth = 640, .TextWrapping = TextWrapping.Wrap, .Visibility = Visibility.Collapsed}
        stack.Children.Add(errorNotice)

        Dim background = MakeButton(CommanderText.T("job.background", lang), role)
        background.IsDefault = inBackground
        Dim start = MakeButton(CommanderText.T("dlg.start", lang), role)
        start.IsDefault = Not inBackground
        Dim queue = MakeButton(CommanderText.T("job.queue", lang), role)
        queue.ToolTip = CommanderText.T("job.queueKey", lang)
        ToolTipService.SetShowOnDisabled(queue, True)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True

        Dim clearError As Action = Sub()
                                       errorNotice.Text = ""
                                       errorNotice.Visibility = Visibility.Collapsed
                                   End Sub
        Dim showError As Action(Of String) = Sub(errorKey)
                                                 errorNotice.Text = CommanderText.T(errorKey, lang)
                                                 errorNotice.Visibility = Visibility.Visible
                                             End Sub
        Dim updateEnabled As Action = Sub()
                                          Dim useSeven = (format.SelectedIndex = 1)
                                          For Each part In form.SevenZipOnly
                                              part.Visibility = If(useSeven, Visibility.Visible, Visibility.Collapsed)
                                          Next
                                          queue.IsEnabled = Not useSeven
                                          queue.ToolTip = CommanderText.T(If(useSeven, "arc.pack.noQueue", "job.queueKey"), lang)
                                          If Not useSeven Then
                                              volumes.Text = ""
                                              password.Clear()
                                          End If
                                          destination.Text = SwitchExtension(destination.Text, If(useSeven, "7z", "zip"))
                                          clearError()
                                      End Sub
        AddHandler format.SelectionChanged, Sub() updateEnabled()
        updateEnabled()

        Dim accept As Func(Of JobChoice, Boolean) = Function(choice)
                                                        Dim useSeven = (format.SelectedIndex = 1)
                                                        Dim options As ArchivePackOptions = Nothing
                                                        Dim errorKey = ""
                                                        If Not ValidateSubmission(destination.Text,
                                                                                  If(useSeven, "7z", "zip"),
                                                                                  If(useSeven, compression.SelectedIndex, -1),
                                                                                  If(useSeven, volumes.Text, ""),
                                                                                  If(useSeven, password.Password, ""),
                                                                                  choice,
                                                                                  sevenZipAvailable,
                                                                                  options,
                                                                                  errorKey) Then
                                                            showError(errorKey)
                                                            Return False
                                                        End If
                                                        clearError()
                                                        form.Submission = New ArchivePackSubmission() With {.Destination = destination.Text,
                                                            .Options = options, .Choice = choice,
                                                            .DeleteSources = deleteSources.IsChecked.GetValueOrDefault()}
                                                        password.Clear()
                                                        window.DialogResult = True
                                                        Return True
                                                    End Function
        Dim chooseQueue As Action = Sub()
                                        If format.SelectedIndex = 1 Then
                                            showError("arc.pack.noQueue")
                                            Return
                                        End If
                                        Dim name = QueuePrompt.Ask(window, queues, lang, role)
                                        If name IsNot Nothing Then accept(New JobChoice() With {.Place = JobPlace.Queue, .QueueName = name})
                                    End Sub
        AddHandler background.Click, Sub() accept(New JobChoice() With {.Place = JobPlace.Background})
        AddHandler start.Click, Sub() accept(New JobChoice() With {.Place = JobPlace.Start})
        AddHandler queue.Click, Sub() chooseQueue()
        AddHandler window.PreviewKeyDown,
            Sub(sender, e)
                If e.Key = Key.F2 AndAlso Keyboard.Modifiers = ModifierKeys.None Then
                    e.Handled = True
                    chooseQueue()
                End If
            End Sub
        AddHandler window.Closed, Sub() password.Clear()
        stack.Children.Add(ButtonRow(helpButton, background, start, queue, cancel))
        window.Content = stack
        AddHandler window.Loaded, Sub() destination.Focus()
        Return form
    End Function

    ' A label with its field beside it; gives both back.
    Private Shared Function AddRow(table As Grid, label As String, control As Control, role As Func(Of String, Brush)) As FrameworkElement()
        Dim row = table.RowDefinitions.Count
        table.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})
        Dim caption As New TextBlock() With {.Text = label, .Margin = New Thickness(0, 3, 12, 3), .Foreground = role("TextPrimary"),
                                             .VerticalAlignment = VerticalAlignment.Center}
        control.Margin = New Thickness(0, 3, 0, 3)
        AutomationProperties.SetName(control, label)
        Grid.SetRow(caption, row)
        Grid.SetRow(control, row)
        Grid.SetColumn(control, 1)
        table.Children.Add(caption)
        table.Children.Add(control)
        Return {caption, control}
    End Function
End Class
