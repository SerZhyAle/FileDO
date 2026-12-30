Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Automation
Imports System.Windows.Threading

' FILEDO-0701: Ctrl+M - the multi-rename window over the selected files and folders.
Partial Public Class CommanderWindow

    Friend Const MultiRenameDebounceMs As Integer = 150

    ' Test seam: stands for the window; answers True for Start.
    Friend Property MultiRenamePromptForTest As Func(Of List(Of RenameRow), Boolean)
    Friend Property MultiRenameOptionsForTest As RenameOptions

    Friend Function MultiRenameShowsCyrFlip() As Boolean
        Return _store.SharedPart.GetFlag(SettingsPageRenamePresets.KeyCyrFlip, True)
    End Function

    ' The optional CyrFlip step: it changes the preview only.
    Private Sub AddCyrFlipRow(owner As FoundProgram, role As Func(Of String, Brush), words As Func(Of String, String),
                              line As WrapPanel, layoutRoot As DockPanel, items As List(Of RenameItem),
                              disk As RenameDiskSnapshot, options As Func(Of RenameOptions), folder As String,
                              ByVal show As Action, ByVal setCorrection As Action(Of Dictionary(Of String, String)))
        If owner Is Nothing OrElse Not owner.Installed Then
            Dim note As New TextBlock() With {.Text = words("mren.noCyrFlip"), .TextWrapping = TextWrapping.Wrap,
                                              .Margin = New Thickness(0, 0, 0, 8)}
            AutomationProperties.SetAutomationId(note, "help:mren-cyrflip")
            line.Children.Add(note)
            Return
        End If
        Dim direction As New ComboBox() With {.MinWidth = 100, .Foreground = role("TextPrimary"),
                                              .Margin = New Thickness(0, 0, 8, 8)}
        AutomationProperties.SetName(direction, words("prog.rename.dir"))
        AutomationProperties.SetAutomationId(direction, "help:mren-cyrflip")
        For Each pair In {Tuple.Create("en", "ru"), Tuple.Create("ru", "en"), Tuple.Create("en", "uk"), Tuple.Create("uk", "en")}
            direction.Items.Add(New ComboBoxItem() With {.Content = pair.Item1 & " -> " & pair.Item2, .Tag = pair})
        Next
        direction.SelectedIndex = 0
        line.Children.Add(direction)
        For Each isCaps In {False, True}
            Dim caps = isCaps
            Dim button = RunDialogParts.MakeButton(words(If(caps, "mren.fixCaps", "mren.fixLayout")), role)
            button.Margin = New Thickness(0, 0, 8, 8)
            AddHandler button.Click,
                Async Sub()
                    Dim o = options()
                    ' The correction is applied before the case change, so ask about the names without it.
                    o.CaseMode = RenameCase.Keep
                    Dim stems = MultiRename.Preview(items, o, Nothing, ColumnRegistry, disk).Select(Function(r) If(r.Item.IsFolder, r.NewName, IO.Path.GetFileNameWithoutExtension(r.NewName))).ToList()
                    Dim pair = DirectCast(DirectCast(direction.SelectedItem, ComboBoxItem).Tag, Tuple(Of String, String))
                    Dim failure As ProgramCallReply = Nothing
                    layoutRoot.IsEnabled = False
                    Dim made = Await Task.Run(Function() CorrectNames(owner, stems, caps, pair.Item1, pair.Item2, folder, failure))
                    layoutRoot.IsEnabled = True
                    If made Is Nothing Then
                        If failure IsNot Nothing Then HandleProgramFailure(owner, failure)
                        Return
                    End If
                    setCorrection(made)
                    show()
                End Sub
            line.Children.Add(button)
        Next
    End Sub

    Private Async Sub OpenMultiRename(c As ActionContext)
        If c.Items.Count = 0 Then Return
        Dim paths = c.Paths
        Dim folder = c.Folder
        Dim plan As RunPlan = Nothing
        Try
            If MultiRenamePromptForTest IsNot Nothing Then
                Dim opts = If(MultiRenameOptionsForTest, New RenameOptions())
                Dim testItems = MultiRename.ReadItems(paths)
                Dim neededFields = MultiRename.ExtractColumnFields(opts)
                If neededFields.Count > 0 Then
                    MultiRename.ResolveColumnValues(testItems, neededFields, ColumnRegistry, CultureInfo.CurrentCulture, _options)
                End If
                Dim rows = MultiRename.Preview(testItems, opts, Nothing, ColumnRegistry)
                If MultiRenamePromptForTest.Invoke(rows) AndAlso MultiRename.Recheck(rows) Then plan = MultiRename.Plan(rows, folder)
            Else
                Dim loaded = Await Task.Run(Function()
                                                Dim read = MultiRename.ReadItems(paths)
                                                Return Tuple.Create(read, MultiRename.SnapshotDisk(read))
                                            End Function)
                plan = AskMultiRename(loaded.Item1, folder, loaded.Item2)
            End If
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", "", ex.Message))
            Return
        End Try
        If plan Is Nothing Then Return
        If RenameBatchSubmitForTest IsNot Nothing Then
            RenameBatchSubmitForTest.Invoke(plan)
        Else
            StartRun(plan)
        End If
    End Sub

    ' The CyrFlip correction of the computed names; Nothing when a call failed (the refusal is shown).
    Private Function CorrectNames(owner As FoundProgram, stems As IEnumerable(Of String), isCaps As Boolean,
                                  fromLang As String, toLang As String, folder As String,
                                  ByRef failure As ProgramCallReply) As Dictionary(Of String, String)
        Dim verb = If(isCaps, "text flip-case", "text convert")
        Dim exe = owner.ExeForVerb(verb)
        If String.IsNullOrEmpty(exe) Then Return Nothing
        Dim passJson = owner.Probe.JsonVerbs.Count = 0 OrElse owner.Probe.JsonVerbs.Contains(verb)
        Dim passRes = owner.Probe.ResultVerbs.Contains(verb)
        Dim map As New Dictionary(Of String, String)(StringComparer.Ordinal)
        For Each stem In stems.Distinct(StringComparer.Ordinal).Where(Function(s) s.Length > 0)
            Dim args = If(isCaps, ProgramFunctionsExtra.CyrFlipFlipCaseArgs(stem),
                          ProgramFunctionsExtra.CyrFlipTextConvertArgs(stem, fromLang, toLang))
            Dim reply = CallProgramVerb(owner, verb, exe, args, passJson, passRes, folder)
            If Not reply.Ok Then
                failure = reply
                Return Nothing
            End If
            Dim text = ""
            Dim node = TryCast(reply.Data?("text"), JsonValue)
            If node IsNot Nothing AndAlso node.TryGetValue(text) AndAlso Not String.IsNullOrEmpty(text) Then map(stem) = text
        Next
        Return map
    End Function

    Friend Function AskMultiRename(items As List(Of RenameItem), folder As String,
                                   Optional diskSnapshot As RenameDiskSnapshot = Nothing) As RunPlan
        Dim disk = If(diskSnapshot, MultiRename.SnapshotDisk(items))
        Dim lang = LanguageCode
        Dim words = Function(key As String) CommanderText.T(key, lang)
        Dim title = ActionTexts.ActionName("files.multiRename", lang).TrimEnd("."c)
        Dim role As Func(Of String, Brush) = AddressOf Me.Role
        Dim w = RunDialogParts.MakeWindow(title, role)
        w.Owner = Me
        w.FontFamily = FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(900, SystemParameters.WorkArea.Width * 0.8)
        w.Height = Math.Min(640, SystemParameters.WorkArea.Height * 0.8)

        Dim form As New StackPanel()
        Dim line As WrapPanel = Nothing
        Dim newLine = Sub()
                          line = New WrapPanel()
                          form.Children.Add(line)
                      End Sub
        Dim add = Sub(key As String, control As Control, width As Double)
                      Dim cell As New StackPanel() With {.Margin = New Thickness(0, 0, 12, 8)}
                      cell.Children.Add(New TextBlock() With {.Text = words(key)})
                      control.Width = width
                      AutomationProperties.SetName(control, words(key))
                      cell.Children.Add(control)
                      line.Children.Add(cell)
                  End Sub
        Dim box = Function(text As String) New TextBox() With {.Text = text, .Foreground = role("TextPrimary"),
                                                              .Background = role("SurfaceSunken"), .BorderBrush = role("Border")}

        Dim presetBox As New ComboBox() With {.Foreground = role("TextPrimary")}
        presetBox.Items.Add(New ComboBoxItem() With {.Content = words("mren.preset.custom"), .Tag = ""})
        For Each id In MultiRename.PresetIds
            presetBox.Items.Add(New ComboBoxItem() With {.Content = words("mren.preset." & id), .Tag = id})
        Next
        presetBox.SelectedIndex = 0
        Dim nameBox = box("[N]")
        Dim extBox = box("[E]")
        Dim colInsertBox As New ComboBox() With {.Foreground = role("TextPrimary")}
        colInsertBox.Items.Add(New ComboBoxItem() With {.Content = words("mren.insertColumn"), .Tag = ""})
        If ColumnRegistry IsNot Nothing Then
            For Each f In ColumnRegistry.AllFields()
                colInsertBox.Items.Add(New ComboBoxItem() With {.Content = f.DisplayHeader(lang) & " ([=" & f.Id & "])", .Tag = f.Id})
            Next
        End If
        colInsertBox.SelectedIndex = 0
        Dim findBox = box("")
        Dim replaceBox = box("")
        Dim regexBox As New CheckBox() With {.Content = words("mren.regex"), .Foreground = role("TextPrimary"),
                                             .VerticalAlignment = VerticalAlignment.Bottom, .Margin = New Thickness(0, 0, 0, 10)}
        Dim caseBox As New ComboBox() With {.Foreground = role("TextPrimary")}
        For Each mode In [Enum].GetNames(Of RenameCase)()
            caseBox.Items.Add(words("mren.case." & mode))
        Next
        caseBox.SelectedIndex = 0
        Dim startBox = box("1")
        Dim stepBox = box("1")
        Dim widthBox = box("1")

        newLine()
        add("mren.preset", presetBox, 300)
        add("mren.nameMask", nameBox, 260)
        add("mren.extMask", extBox, 120)
        add("mren.insertColumn", colInsertBox, 220)
        form.Children.Add(New TextBlock() With {.Text = words("mren.tokens"), .TextWrapping = TextWrapping.Wrap,
                                                .Margin = New Thickness(0, 0, 0, 8)})
        newLine()
        add("mren.find", findBox, 180)
        add("mren.replace", replaceBox, 180)
        line.Children.Add(regexBox)
        newLine()
        add("mren.case", caseBox, 220)
        add("mren.counterStart", startBox, 80)
        add("mren.counterStep", stepBox, 60)
        add("mren.counterWidth", widthBox, 60)

        Dim listView As New ListView() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
                                             .BorderBrush = role("Border")}
        AutomationProperties.SetName(listView, title)
        Dim gv As New GridView()
        For Each column In {Tuple.Create("prog.rename.old", "OldName", 300.0), Tuple.Create("prog.rename.new", "NewName", 300.0),
                            Tuple.Create("prog.rename.state", "StateText", 220.0)}
            gv.Columns.Add(New GridViewColumn() With {.Header = words(column.Item1), .Width = column.Item3,
                                                      .DisplayMemberBinding = New Binding(column.Item2)})
        Next
        listView.View = gv

        Dim startBtn = RunDialogParts.MakeButton(words("prog.rename.apply"), role)
        Dim cancelBtn = RunDialogParts.MakeButton(words("hed.cancel"), role)
        cancelBtn.IsCancel = True

        ' The parts the help page names (CommanderHelpContent.RenameMany).
        For Each part In New Dictionary(Of String, Control) From {
                {"mren-preset", presetBox}, {"mren-name-mask", nameBox}, {"mren-find", findBox}, {"mren-case", caseBox},
                {"mren-counter", startBox}, {"mren-preview", listView}, {"mren-start", startBtn}}
            AutomationProperties.SetAutomationId(part.Value, "help:" & part.Key)
        Next

        Dim correction As Dictionary(Of String, String) = Nothing
        Dim rows As New List(Of RenameRow)()
        Dim loading = False
        Dim colCts As CancellationTokenSource = Nothing
        Dim dialogClosed = False
        Dim debounceTimer As New DispatcherTimer(DispatcherPriority.Background, w.Dispatcher) With {
            .Interval = TimeSpan.FromMilliseconds(MultiRenameDebounceMs)
        }
        Dim cancelColResolve = Sub()
                                   Dim prev = Interlocked.Exchange(colCts, Nothing)
                                   If prev IsNot Nothing Then
                                       Try
                                           prev.Cancel()
                                       Catch
                                       End Try
                                       prev.Dispose()
                                   End If
                               End Sub
        AddHandler w.Closed, Sub()
                                 dialogClosed = True
                                 debounceTimer.Stop()
                                 cancelColResolve()
                             End Sub

        Dim options = Function() As RenameOptions
                          Dim o As New RenameOptions() With {.NameMask = nameBox.Text, .ExtMask = extBox.Text,
                              .Find = findBox.Text, .Replace = replaceBox.Text, .UseRegex = regexBox.IsChecked.GetValueOrDefault(),
                              .CaseMode = CType(Math.Max(0, caseBox.SelectedIndex), RenameCase)}
                          Dim n = 0
                          If Integer.TryParse(startBox.Text, n) Then o.CounterStart = n
                          If Integer.TryParse(stepBox.Text, n) Then o.CounterStep = n
                          If Integer.TryParse(widthBox.Text, n) Then o.CounterWidth = n
                          Return o
                      End Function
        Dim show = Sub()
                       Dim viewRows As New List(Of Object)(rows.Count)
                       For i = 0 To rows.Count - 1
                           Dim r = rows(i)
                           Dim key = If(r.Status = "missing" OrElse r.Status = "pending" OrElse r.Status = "stale" OrElse r.Status = "nested",
                                        "mren.status.", "prog.rename.status.") & r.Status
                           viewRows.Add(New With {.OldName = r.OldName, .NewName = r.NewName, .StateText = words(key)})
                       Next
                       listView.ItemsSource = viewRows
                       startBtn.IsEnabled = MultiRename.CanStart(rows)
                   End Sub
        ' An edit drops the correction: it belongs to the names it was made from.
        Dim refresh = Sub()
                          debounceTimer.Stop()
                          If loading OrElse dialogClosed Then Return
                          correction = Nothing
                          Dim opts = options()
                          Dim reg = ColumnRegistry
                          rows = MultiRename.Preview(items, opts, Nothing, reg, disk)
                          show()
                          Dim needed = MultiRename.ExtractColumnFields(opts).
                              Where(Function(spec) items.Any(Function(it) it.Exists AndAlso (it.ColumnValues Is Nothing OrElse Not it.ColumnValues.ContainsKey(spec)))).
                              ToList()
                          cancelColResolve()
                          If needed.Count = 0 OrElse reg Is Nothing Then Return
                          Dim cts As New CancellationTokenSource()
                          colCts = cts
                          Dim token = cts.Token
                          Dim cult = CultureInfo.CurrentCulture
                          Dim lookOpts = _options
                          Task.Run(Sub()
                                       Try
                                           MultiRename.ResolveColumnValues(items, needed, reg, cult, lookOpts, token)
                                       Catch ex As OperationCanceledException
                                           Return
                                       Catch
                                       End Try
                                       If token.IsCancellationRequested OrElse dialogClosed Then Return
                                       w.Dispatcher.BeginInvoke(
                                           Sub()
                                               If token.IsCancellationRequested OrElse dialogClosed OrElse colCts IsNot cts Then Return
                                               rows = MultiRename.Preview(items, options(), correction, reg, disk)
                                               show()
                                           End Sub)
                                   End Sub, token)
                      End Sub
        Dim scheduleRefresh = Sub()
                                  If loading OrElse dialogClosed Then Return
                                  debounceTimer.Stop()
                                  debounceTimer.Start()
                              End Sub
        AddHandler debounceTimer.Tick, Sub()
                                           debounceTimer.Stop()
                                           refresh()
                                       End Sub

        For Each field In {nameBox, extBox, findBox, replaceBox, startBox, stepBox, widthBox}
            AddHandler field.TextChanged, Sub() scheduleRefresh()
        Next
        AddHandler regexBox.Click, Sub() refresh()
        AddHandler caseBox.SelectionChanged, Sub() refresh()
        AddHandler colInsertBox.SelectionChanged,
            Sub()
                Dim id = TryCast(TryCast(colInsertBox.SelectedItem, ComboBoxItem)?.Tag, String)
                If String.IsNullOrEmpty(id) Then Return
                Dim token = "[=" & id & "]"
                Dim caret = nameBox.SelectionStart
                nameBox.Text = nameBox.Text.Insert(Math.Max(0, Math.Min(caret, nameBox.Text.Length)), token)
                nameBox.SelectionStart = Math.Min(nameBox.Text.Length, caret + token.Length)
                colInsertBox.SelectedIndex = 0
                nameBox.Focus()
            End Sub
        AddHandler presetBox.SelectionChanged,
            Sub()
                Dim id = TryCast(TryCast(presetBox.SelectedItem, ComboBoxItem)?.Tag, String)
                If String.IsNullOrEmpty(id) Then Return
                Dim o = MultiRename.Preset(id)
                loading = True
                nameBox.Text = o.NameMask
                extBox.Text = o.ExtMask
                findBox.Text = o.Find
                replaceBox.Text = o.Replace
                regexBox.IsChecked = o.UseRegex
                caseBox.SelectedIndex = CInt(o.CaseMode)
                startBox.Text = o.CounterStart.ToString()
                stepBox.Text = o.CounterStep.ToString()
                widthBox.Text = o.CounterWidth.ToString()
                loading = False
                refresh()
            End Sub

        ' Disabled while CyrFlip works, so no edit can cross its answer.
        Dim layoutRoot As New DockPanel() With {.Margin = New Thickness(12)}

        ' The optional CyrFlip step: it changes the preview only.
        If MultiRenameShowsCyrFlip() Then
            newLine()
            Dim setCorr As Action(Of Dictionary(Of String, String)) = Sub(m)
                                                                          debounceTimer.Stop()
                                                                          correction = m
                                                                          rows = MultiRename.Preview(items, options(), correction, ColumnRegistry, disk)
                                                                      End Sub
            AddCyrFlipRow(FoundProgramByKey("cyrflip"), role, words, line, layoutRoot, items, disk, options, folder, show, setCorr)
        End If

        Dim confirmed = False
        AddHandler startBtn.Click,
            Sub()
                If debounceTimer.IsEnabled Then
                    debounceTimer.Stop()
                    refresh()
                End If
                If Not MultiRename.CanStart(rows) Then Return
                If Not MultiRename.Recheck(rows) Then
                    show()
                    Return
                End If
                confirmed = True
                w.DialogResult = True
            End Sub

        DockPanel.SetDock(form, Dock.Top)
        layoutRoot.Children.Add(form)
        Dim buttons = RunDialogParts.ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.RenameMany, lang, role), startBtn, cancelBtn)
        DockPanel.SetDock(buttons, Dock.Bottom)
        layoutRoot.Children.Add(buttons)
        layoutRoot.Children.Add(listView)
        w.Content = layoutRoot
        AddHandler w.Loaded, Sub() nameBox.Focus()
        refresh()
        If Not (w.ShowDialog().GetValueOrDefault() AndAlso confirmed) Then Return Nothing
        Return MultiRename.Plan(rows, folder)
    End Function

End Class
