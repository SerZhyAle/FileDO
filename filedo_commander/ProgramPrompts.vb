Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Windows.Automation

' Small themed dialogs for doc2html, CyrFlip and Share Manager actions (FILEDO-0435).
' Every window is built through RunDialogParts.MakeWindow with palette role brushes and safe defaults.

Public NotInheritable Class Doc2HtmlConvertPrompt

    Public Shared Function Ask(owner As Window, itemCount As Integer, initialFolder As String, queues As IList(Of String),
                               lang As String, role As Func(Of String, Brush),
                               Optional enter As JobPlace = JobPlace.Start) As Doc2HtmlConvertOptions
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.doc2html.convert", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim label = CommanderText.T("prog.doc2html.folder", lang)
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 4)})
        Dim folderBox As New TextBox() With {.Text = If(initialFolder, ""), .MinWidth = 460, .Background = role("SurfaceSunken"),
                                             .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(folderBox, label)
        stack.Children.Add(folderBox)
        stack.Children.Add(New TextBlock() With {
            .Text = String.Format(CultureInfo.GetCultureInfo(lang), CommanderText.T("prog.doc2html.folderHint", lang), itemCount),
            .Foreground = role("TextMuted"), .Margin = New Thickness(0, 4, 0, 0), .TextWrapping = TextWrapping.Wrap, .MaxWidth = 460})

        Dim start = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        Dim background = RunDialogParts.MakeButton(CommanderText.T("job.background", lang), role)
        Dim queue = RunDialogParts.MakeButton(CommanderText.T("job.queue", lang), role)
        start.IsDefault = enter = JobPlace.Start
        background.IsDefault = enter = JobPlace.Background
        queue.IsDefault = enter = JobPlace.Queue
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True

        Dim result As Doc2HtmlConvertOptions = Nothing
        Dim accept = Sub(choice As JobChoice)
                         result = New Doc2HtmlConvertOptions With {
                             .OutputFolder = If(folderBox.Text, "").Trim(),
                             .Choice = choice
                         }
                         w.DialogResult = True
                     End Sub
        AddHandler start.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Start})
        AddHandler background.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Background})
        AddHandler queue.Click, Sub()
                                    Dim q = QueuePrompt.Ask(w, queues, lang, role)
                                    If q IsNot Nothing Then accept(New JobChoice With {.Place = JobPlace.Queue, .QueueName = q})
                                End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(start, background, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() folderBox.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class Doc2HtmlTranslatePrompt

    Public Shared Function Ask(owner As Window, queues As IList(Of String), lang As String,
                               role As Func(Of String, Brush),
                               Optional enter As JobPlace = JobPlace.Start) As Doc2HtmlTranslateOptions
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.doc2html.translate", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim engineLabel = CommanderText.T("prog.doc2html.engine", lang)
        stack.Children.Add(New TextBlock() With {.Text = engineLabel, .Margin = New Thickness(0, 0, 0, 4)})
        Dim localRadio As New RadioButton() With {.Content = CommanderText.T("prog.doc2html.engineLocal", lang),
                                                  .IsChecked = True, .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 2)}
        Dim paidRadio As New RadioButton() With {.Content = CommanderText.T("prog.doc2html.enginePaid", lang),
                                                 .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 6)}
        stack.Children.Add(localRadio)
        stack.Children.Add(paidRadio)

        Dim modelLabel = CommanderText.T("prog.doc2html.model", lang)
        Dim modelCaption As New TextBlock() With {.Text = modelLabel, .Margin = New Thickness(0, 4, 0, 2)}
        Dim modelBox As New TextBox() With {.Text = "", .MinWidth = 320, .Background = role("SurfaceSunken"),
                                            .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(modelBox, modelLabel)
        stack.Children.Add(modelCaption)
        stack.Children.Add(modelBox)

        Dim costLabel = CommanderText.T("prog.doc2html.maxCost", lang)
        Dim costCaption As New TextBlock() With {.Text = costLabel, .Margin = New Thickness(0, 6, 0, 2), .Visibility = Visibility.Collapsed}
        Dim costBox As New TextBox() With {.Text = "", .MinWidth = 180, .Background = role("SurfaceSunken"),
                                           .Foreground = role("TextPrimary"), .BorderBrush = role("Accent"), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetName(costBox, costLabel)
        stack.Children.Add(costCaption)
        stack.Children.Add(costBox)

        Dim langRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 8, 0, 0)}
        Dim srcLabel = CommanderText.T("prog.doc2html.srcLang", lang)
        Dim dstLabel = CommanderText.T("prog.doc2html.dstLang", lang)
        langRow.Children.Add(New TextBlock() With {.Text = srcLabel, .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 6, 0)})
        Dim srcBox As New TextBox() With {.Text = "en", .Width = 64, .Background = role("SurfaceSunken"),
                                          .Foreground = role("TextPrimary"), .BorderBrush = role("Border"), .Margin = New Thickness(0, 0, 14, 0)}
        AutomationProperties.SetName(srcBox, srcLabel)
        langRow.Children.Add(srcBox)
        langRow.Children.Add(New TextBlock() With {.Text = dstLabel, .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 6, 0)})
        Dim dstBox As New TextBox() With {.Text = If(lang = "en", "ru", lang), .Width = 64, .Background = role("SurfaceSunken"),
                                          .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(dstBox, dstLabel)
        langRow.Children.Add(dstBox)
        stack.Children.Add(langRow)

        Dim errText As New TextBlock() With {.Text = CommanderText.T("prog.doc2html.needCost", lang), .Foreground = role("TextMuted"),
                                             .Margin = New Thickness(0, 6, 0, 0), .Visibility = Visibility.Collapsed}
        stack.Children.Add(errText)

        Dim toggleEngine = Sub()
                               Dim paid = paidRadio.IsChecked.GetValueOrDefault()
                               modelCaption.Visibility = If(paid, Visibility.Collapsed, Visibility.Visible)
                               modelBox.Visibility = If(paid, Visibility.Collapsed, Visibility.Visible)
                               costCaption.Visibility = If(paid, Visibility.Visible, Visibility.Collapsed)
                               costBox.Visibility = If(paid, Visibility.Visible, Visibility.Collapsed)
                               errText.Visibility = Visibility.Collapsed
                           End Sub
        AddHandler localRadio.Checked, Sub() toggleEngine()
        AddHandler paidRadio.Checked, Sub() toggleEngine()

        Dim start = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        Dim background = RunDialogParts.MakeButton(CommanderText.T("job.background", lang), role)
        Dim queue = RunDialogParts.MakeButton(CommanderText.T("job.queue", lang), role)
        start.IsDefault = enter = JobPlace.Start
        background.IsDefault = enter = JobPlace.Background
        queue.IsDefault = enter = JobPlace.Queue
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True

        Dim result As Doc2HtmlTranslateOptions = Nothing
        Dim accept = Sub(choice As JobChoice)
                         Dim paid = paidRadio.IsChecked.GetValueOrDefault()
                         Dim maxCost = 0.0
                         If paid AndAlso Not ProgramFunctionsExtra.TryParsePositiveCost(costBox.Text, maxCost) Then
                             errText.Visibility = Visibility.Visible
                             costBox.Focus()
                             Return
                         End If
                         result = New Doc2HtmlTranslateOptions With {
                             .UsePaidGoogle = paid,
                             .MaxCostUsd = maxCost,
                             .OllamaModel = If(modelBox.Text, "").Trim(),
                             .SourceLang = If(srcBox.Text, "").Trim(),
                             .TargetLang = If(dstBox.Text, "").Trim(),
                             .Choice = choice
                         }
                         w.DialogResult = True
                     End Sub
        AddHandler start.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Start})
        AddHandler background.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Background})
        AddHandler queue.Click, Sub()
                                    Dim q = QueuePrompt.Ask(w, queues, lang, role)
                                    If q IsNot Nothing Then accept(New JobChoice With {.Place = JobPlace.Queue, .QueueName = q})
                                End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(start, background, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() localRadio.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class LayoutRenamePrompt

    ' Preview table for CyrFlip layout / CapsLock renaming. When `recompute` is given, a direction selector
    ' lets the owner switch layout pairs (en -> ru, ru -> en, en -> uk, uk -> en) before confirming.
    Public Shared Function Ask(owner As Window, title As String, initialRows As List(Of RenamePreviewRow),
                               recompute As Func(Of String, String, List(Of RenamePreviewRow)),
                               lang As String, role As Func(Of String, Brush)) As List(Of RenamePreviewRow)
        Dim w = RunDialogParts.MakeWindow(title, role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(760, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(460, SystemParameters.WorkArea.Height * 0.55)

        Dim layout As New DockPanel() With {.Margin = New Thickness(12)}
        Dim currentRows = If(initialRows, New List(Of RenamePreviewRow)())

        Dim listView As New ListView() With {
            .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")
        }
        AutomationProperties.SetName(listView, title)
        Dim gv As New GridView()
        gv.Columns.Add(New GridViewColumn() With {.Header = CommanderText.T("prog.rename.old", lang), .Width = 240, .DisplayMemberBinding = New Binding("OldName")})
        gv.Columns.Add(New GridViewColumn() With {.Header = CommanderText.T("prog.rename.new", lang), .Width = 240, .DisplayMemberBinding = New Binding("NewName")})
        gv.Columns.Add(New GridViewColumn() With {.Header = CommanderText.T("prog.rename.state", lang), .Width = 140, .DisplayMemberBinding = New Binding("StateText")})
        listView.View = gv

        Dim renameBtn = RunDialogParts.MakeButton(CommanderText.T("prog.rename.apply", lang), role)
        Dim cancelBtn = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancelBtn.IsCancel = True
        cancelBtn.IsDefault = True

        Dim populate = Sub(rows As List(Of RenamePreviewRow))
                           currentRows = If(rows, New List(Of RenamePreviewRow)())
                           listView.Items.Clear()
                           Dim okCount = 0
                           For Each r In currentRows
                               If r.Status = "ok" Then okCount += 1
                               listView.Items.Add(New With {
                                   .OldName = r.OldName,
                                   .NewName = r.NewName,
                                   .StateText = CommanderText.T("prog.rename.status." & r.Status, lang)
                               })
                           Next
                           renameBtn.IsEnabled = okCount > 0
                       End Sub

        If recompute IsNot Nothing Then
            Dim dirRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 8)}
            Dim dirLabel = CommanderText.T("prog.rename.dir", lang)
            dirRow.Children.Add(New TextBlock() With {.Text = dirLabel, .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 8, 0)})
            Dim dirBox As New ComboBox() With {.MinWidth = 160, .Foreground = role("TextPrimary")}
            AutomationProperties.SetName(dirBox, dirLabel)
            For Each pair In {Tuple.Create("en", "ru"), Tuple.Create("ru", "en"), Tuple.Create("en", "uk"), Tuple.Create("uk", "en")}
                dirBox.Items.Add(New ComboBoxItem() With {.Content = pair.Item1 & " -> " & pair.Item2, .Tag = pair})
            Next
            dirBox.SelectedIndex = 0
            AddHandler dirBox.SelectionChanged, Sub()
                                                    Dim it = TryCast(dirBox.SelectedItem, ComboBoxItem)
                                                    Dim pair = TryCast(it?.Tag, Tuple(Of String, String))
                                                    If pair IsNot Nothing Then populate(recompute.Invoke(pair.Item1, pair.Item2))
                                                End Sub
            dirRow.Children.Add(dirBox)
            DockPanel.SetDock(dirRow, Dock.Top)
            layout.Children.Add(dirRow)
        End If

        Dim confirmed = False
        AddHandler renameBtn.Click, Sub()
                                        confirmed = True
                                        w.DialogResult = True
                                    End Sub
        Dim buttons = RunDialogParts.ButtonRow(renameBtn, cancelBtn)
        DockPanel.SetDock(buttons, Dock.Bottom)
        layout.Children.Add(buttons)
        layout.Children.Add(listView)
        populate(currentRows)
        w.Content = layout
        AddHandler w.Loaded, Sub() cancelBtn.Focus()
        Return If(w.ShowDialog().GetValueOrDefault() AndAlso confirmed, currentRows, Nothing)
    End Function

End Class

Public NotInheritable Class CaptureTargetPrompt

    Public Shared Function Ask(owner As Window, title As String, isRecording As Boolean, windows As IList(Of CyrFlipWindowInfo),
                               allowWindow As Boolean, defaultOutFile As String, lang As String,
                               role As Func(Of String, Brush)) As CaptureOptions
        Dim w = RunDialogParts.MakeWindow(title, role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim screenRadio As New RadioButton() With {.Content = CommanderText.T("prog.capture.screen", lang),
                                                   .IsChecked = True, .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 4)}
        stack.Children.Add(screenRadio)
        Dim winRadio As New RadioButton() With {.Content = CommanderText.T("prog.capture.window", lang),
                                                .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 4),
                                                .IsEnabled = allowWindow AndAlso windows IsNot Nothing AndAlso windows.Count > 0}
        stack.Children.Add(winRadio)
        Dim winBox As New ComboBox() With {.MinWidth = 420, .Foreground = role("TextPrimary"), .IsEnabled = False}
        AutomationProperties.SetName(winBox, CommanderText.T("prog.capture.window", lang))
        If windows IsNot Nothing Then
            For Each info In windows
                winBox.Items.Add(New ComboBoxItem() With {.Content = info.Display(), .Tag = info})
            Next
            If winBox.Items.Count > 0 Then winBox.SelectedIndex = 0
        End If
        AddHandler screenRadio.Checked, Sub() winBox.IsEnabled = False
        AddHandler winRadio.Checked, Sub() winBox.IsEnabled = True
        stack.Children.Add(winBox)

        Dim formatBox As ComboBox = Nothing
        If isRecording Then
            Dim fmtLabel = CommanderText.T("prog.record.format", lang)
            stack.Children.Add(New TextBlock() With {.Text = fmtLabel, .Margin = New Thickness(0, 8, 0, 4)})
            formatBox = New ComboBox() With {.MinWidth = 140, .Foreground = role("TextPrimary")}
            AutomationProperties.SetName(formatBox, fmtLabel)
            formatBox.Items.Add(New ComboBoxItem() With {.Content = "MP4", .Tag = "mp4"})
            formatBox.Items.Add(New ComboBoxItem() With {.Content = "GIF", .Tag = "gif"})
            formatBox.SelectedIndex = 0
            stack.Children.Add(formatBox)
        End If

        Dim outLabel = CommanderText.T("prog.capture.out", lang)
        stack.Children.Add(New TextBlock() With {.Text = outLabel, .Margin = New Thickness(0, 8, 0, 4)})
        Dim outBox As New TextBox() With {.Text = If(defaultOutFile, ""), .MinWidth = 440, .Background = role("SurfaceSunken"),
                                          .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(outBox, outLabel)
        stack.Children.Add(outBox)

        Dim startBtn = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        startBtn.IsDefault = True
        Dim cancelBtn = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancelBtn.IsCancel = True
        Dim result As CaptureOptions = Nothing
        AddHandler startBtn.Click, Sub()
                                       If String.IsNullOrWhiteSpace(outBox.Text) Then Return
                                       Dim win = TryCast(TryCast(winBox.SelectedItem, ComboBoxItem)?.Tag, CyrFlipWindowInfo)
                                       Dim fmt = If(CStr(TryCast(formatBox?.SelectedItem, ComboBoxItem)?.Tag), "mp4")
                                       result = New CaptureOptions With {
                                           .UseWindow = winRadio.IsChecked.GetValueOrDefault() AndAlso win IsNot Nothing,
                                           .WindowPid = If(win IsNot Nothing, win.Pid, 0),
                                           .WindowTitle = If(win IsNot Nothing, win.Title, ""),
                                           .Format = fmt,
                                           .OutputFile = outBox.Text.Trim()
                                       }
                                       w.DialogResult = True
                                   End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(startBtn, cancelBtn))
        w.Content = stack
        AddHandler w.Loaded, Sub() startBtn.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class PictureShrinkPrompt

    Public Shared Function Ask(owner As Window, initialFolder As String, queues As IList(Of String),
                               lang As String, role As Func(Of String, Brush),
                               Optional enter As JobPlace = JobPlace.Start) As PictureShrinkOptions
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.cyrflip.shrink", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim folderLabel = CommanderText.T("prog.resize.folder", lang)
        stack.Children.Add(New TextBlock() With {.Text = folderLabel, .Margin = New Thickness(0, 0, 0, 4)})
        Dim folderBox As New TextBox() With {.Text = If(initialFolder, ""), .MinWidth = 440, .Background = role("SurfaceSunken"),
                                             .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(folderBox, folderLabel)
        stack.Children.Add(folderBox)

        Dim widthLabel = CommanderText.T("prog.shrink.width", lang)
        stack.Children.Add(New TextBlock() With {.Text = widthLabel, .Margin = New Thickness(0, 8, 0, 4)})
        Dim widthBox As New ComboBox() With {.IsEditable = True, .MinWidth = 160, .Foreground = role("TextPrimary")}
        AutomationProperties.SetName(widthBox, widthLabel)
        For Each preset In {"800", "1280", "1600", "1920"}
            widthBox.Items.Add(preset)
        Next
        widthBox.Text = ProgramFunctionsExtra.DefaultShrinkWidth.ToString(CultureInfo.InvariantCulture)
        stack.Children.Add(widthBox)

        Dim bad As New TextBlock() With {.Text = CommanderText.T("prog.resize.badSize", lang), .Foreground = role("TextMuted"),
                                         .Margin = New Thickness(0, 6, 0, 0), .Visibility = Visibility.Collapsed}
        stack.Children.Add(bad)

        Dim start = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        Dim background = RunDialogParts.MakeButton(CommanderText.T("job.background", lang), role)
        Dim queue = RunDialogParts.MakeButton(CommanderText.T("job.queue", lang), role)
        start.IsDefault = enter = JobPlace.Start
        background.IsDefault = enter = JobPlace.Background
        queue.IsDefault = enter = JobPlace.Queue
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True

        Dim result As PictureShrinkOptions = Nothing
        Dim accept = Sub(choice As JobChoice)
                         Dim px As Integer
                         If Not Integer.TryParse(If(widthBox.Text, "").Trim(), NumberStyles.None, CultureInfo.InvariantCulture, px) OrElse
                            px < ProgramFunctions.MinResizeSide OrElse px > ProgramFunctions.MaxResizeSide OrElse
                            String.IsNullOrWhiteSpace(folderBox.Text) Then
                             bad.Visibility = Visibility.Visible
                             Return
                         End If
                         result = New PictureShrinkOptions With {.DestinationFolder = folderBox.Text.Trim(), .WidthPx = px, .Choice = choice}
                         w.DialogResult = True
                     End Sub
        AddHandler start.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Start})
        AddHandler background.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Background})
        AddHandler queue.Click, Sub()
                                    Dim q = QueuePrompt.Ask(w, queues, lang, role)
                                    If q IsNot Nothing Then accept(New JobChoice With {.Place = JobPlace.Queue, .QueueName = q})
                                End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(start, background, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() folderBox.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class PictureCropPrompt

    Public Shared Function Ask(owner As Window, defaultOutFile As String, lang As String,
                               role As Func(Of String, Brush)) As PictureCropOptions
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.cyrflip.crop", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal}
        Dim mkBox = Function(lblKey As String, defVal As String) As TextBox
                        Dim lbl = CommanderText.T(lblKey, lang)
                        row.Children.Add(New TextBlock() With {.Text = lbl, .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 4, 0)})
                        Dim tb As New TextBox() With {.Text = defVal, .Width = 70, .Margin = New Thickness(0, 0, 10, 0),
                                                      .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
                        AutomationProperties.SetName(tb, lbl)
                        row.Children.Add(tb)
                        Return tb
                    End Function
        Dim xBox = mkBox("prog.crop.x", "0")
        Dim yBox = mkBox("prog.crop.y", "0")
        Dim wBox = mkBox("prog.crop.w", "640")
        Dim hBox = mkBox("prog.crop.h", "480")
        stack.Children.Add(row)

        Dim outLabel = CommanderText.T("prog.capture.out", lang)
        stack.Children.Add(New TextBlock() With {.Text = outLabel, .Margin = New Thickness(0, 8, 0, 4)})
        Dim outBox As New TextBox() With {.Text = If(defaultOutFile, ""), .MinWidth = 420, .Background = role("SurfaceSunken"),
                                          .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(outBox, outLabel)
        stack.Children.Add(outBox)

        Dim bad As New TextBlock() With {.Text = CommanderText.T("prog.crop.bad", lang), .Foreground = role("TextMuted"),
                                         .Margin = New Thickness(0, 6, 0, 0), .Visibility = Visibility.Collapsed}
        stack.Children.Add(bad)

        Dim ok = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        ok.IsDefault = True
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        Dim result As PictureCropOptions = Nothing
        AddHandler ok.Click, Sub()
                                 Dim x, y, cw, ch As Integer
                                 If Not Integer.TryParse(xBox.Text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, x) OrElse
                                    Not Integer.TryParse(yBox.Text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, y) OrElse
                                    Not Integer.TryParse(wBox.Text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, cw) OrElse
                                    Not Integer.TryParse(hBox.Text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, ch) OrElse
                                    cw < 1 OrElse ch < 1 OrElse String.IsNullOrWhiteSpace(outBox.Text) Then
                                     bad.Visibility = Visibility.Visible
                                     Return
                                 End If
                                 result = New PictureCropOptions With {.X = x, .Y = y, .Width = cw, .Height = ch, .OutputFile = outBox.Text.Trim()}
                                 w.DialogResult = True
                             End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() xBox.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class SimpleTextPrompt

    Public Shared Function Ask(owner As Window, title As String, label As String, initial As String,
                               lang As String, role As Func(Of String, Brush)) As String
        Dim w = RunDialogParts.MakeWindow(title, role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 4)})
        Dim box As New TextBox() With {.Text = If(initial, ""), .MinWidth = 380, .Background = role("SurfaceSunken"),
                                       .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(box, label)
        stack.Children.Add(box)
        Dim ok = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        ok.IsDefault = True
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        Dim answer As String = Nothing
        AddHandler ok.Click, Sub()
                                 If String.IsNullOrWhiteSpace(box.Text) Then Return
                                 answer = box.Text.Trim()
                                 w.DialogResult = True
                             End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub()
                                 box.Focus()
                                 box.SelectAll()
                             End Sub
        Return If(w.ShowDialog() = True, answer, Nothing)
    End Function

End Class

Public NotInheritable Class ShareDevicePrompt

    Public Shared Function Ask(owner As Window, devices As IList(Of ShareDeviceInfo), queues As IList(Of String),
                               lang As String, role As Func(Of String, Brush),
                               Optional enter As JobPlace = JobPlace.Start) As ShareSendOptions
        If devices Is Nothing OrElse devices.Count = 0 Then Return Nothing
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.sharemanager.send", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim label = CommanderText.T("prog.share.device", lang)
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 4)})
        Dim listBox As New ListBox() With {.MinWidth = 380, .MaxHeight = 240, .Background = role("SurfaceSunken"),
                                           .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(listBox, label)
        Dim onlineWord = CommanderText.T("prog.share.online", lang)
        Dim offlineWord = CommanderText.T("prog.share.offline", lang)
        For Each d In devices
            Dim state = If(d.Online, onlineWord, offlineWord)
            Dim caption = d.Name & If(d.Product.Length > 0, " (" & d.Product & ")", "") & " - " & state
            listBox.Items.Add(New ListBoxItem() With {.Content = caption, .Tag = d})
        Next
        listBox.SelectedIndex = 0
        stack.Children.Add(listBox)

        Dim start = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        Dim background = RunDialogParts.MakeButton(CommanderText.T("job.background", lang), role)
        Dim queue = RunDialogParts.MakeButton(CommanderText.T("job.queue", lang), role)
        start.IsDefault = enter = JobPlace.Start
        background.IsDefault = enter = JobPlace.Background
        queue.IsDefault = enter = JobPlace.Queue
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True

        Dim result As ShareSendOptions = Nothing
        Dim accept = Sub(choice As JobChoice)
                         Dim dev = TryCast(TryCast(listBox.SelectedItem, ListBoxItem)?.Tag, ShareDeviceInfo)
                         If dev Is Nothing Then Return
                         result = New ShareSendOptions With {.Device = dev, .Choice = choice}
                         w.DialogResult = True
                     End Sub
        AddHandler start.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Start})
        AddHandler background.Click, Sub() accept(New JobChoice With {.Place = JobPlace.Background})
        AddHandler queue.Click, Sub()
                                    Dim q = QueuePrompt.Ask(w, queues, lang, role)
                                    If q IsNot Nothing Then accept(New JobChoice With {.Place = JobPlace.Queue, .QueueName = q})
                                End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(start, background, queue, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() listBox.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class

Public NotInheritable Class NightlyBackupPrompt

    Public Shared Function Ask(owner As Window, initialDest As String, lang As String,
                               role As Func(Of String, Brush)) As NightlyBackupOptions
        Dim w = RunDialogParts.MakeWindow(ActionTexts.ActionName("prog.sharemanager.nightlyBackup", lang).TrimEnd("."c), role)
        If owner IsNot Nothing Then
            w.Owner = owner
            w.FontFamily = owner.FontFamily
        End If
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        Dim destLabel = CommanderText.T("prog.backup.dest", lang)
        stack.Children.Add(New TextBlock() With {.Text = destLabel, .Margin = New Thickness(0, 0, 0, 4)})
        Dim destBox As New TextBox() With {.Text = If(initialDest, ""), .MinWidth = 440, .Background = role("SurfaceSunken"),
                                           .Foreground = role("TextPrimary"), .BorderBrush = role("Accent")}
        AutomationProperties.SetName(destBox, destLabel)
        stack.Children.Add(destBox)

        Dim row As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 8, 0, 0)}
        Dim timeLabel = CommanderText.T("prog.backup.time", lang)
        row.Children.Add(New TextBlock() With {.Text = timeLabel, .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 6, 0)})
        Dim timeBox As New TextBox() With {.Text = "02:00", .Width = 76, .Margin = New Thickness(0, 0, 14, 0),
                                           .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(timeBox, timeLabel)
        row.Children.Add(timeBox)
        Dim keepLabel = CommanderText.T("prog.backup.keep", lang)
        row.Children.Add(New TextBlock() With {.Text = keepLabel, .VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 0, 6, 0)})
        Dim keepBox As New TextBox() With {.Text = "7", .Width = 64,
                                           .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(keepBox, keepLabel)
        row.Children.Add(keepBox)
        stack.Children.Add(row)

        Dim bad As New TextBlock() With {.Text = CommanderText.T("prog.backup.bad", lang), .Foreground = role("TextMuted"),
                                         .Margin = New Thickness(0, 6, 0, 0), .Visibility = Visibility.Collapsed}
        stack.Children.Add(bad)

        Dim ok = RunDialogParts.MakeButton(CommanderText.T("dlg.start", lang), role)
        ok.IsDefault = True
        Dim cancel = RunDialogParts.MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        Dim result As NightlyBackupOptions = Nothing
        AddHandler ok.Click, Sub()
                                 Dim keepVal As Integer = 7
                                 If String.IsNullOrWhiteSpace(destBox.Text) OrElse
                                    Not ProgramFunctionsExtra.IsValidDailyTime(timeBox.Text) OrElse
                                    Not Integer.TryParse(keepBox.Text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, keepVal) OrElse
                                    keepVal < 1 OrElse keepVal > 999 Then
                                     bad.Visibility = Visibility.Visible
                                     Return
                                 End If
                                 result = New NightlyBackupOptions With {
                                     .DestinationFolder = destBox.Text.Trim(),
                                     .DailyTime = timeBox.Text.Trim(),
                                     .KeepCount = keepVal
                                 }
                                 w.DialogResult = True
                             End Sub
        stack.Children.Add(RunDialogParts.ButtonRow(ok, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() destBox.Focus()
        Return If(w.ShowDialog() = True, result, Nothing)
    End Function

End Class
