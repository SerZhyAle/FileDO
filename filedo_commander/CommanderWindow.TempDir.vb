Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Automation

' The "TEMP folder" window (FILEDO-1298), a face of "filedo tempdir". Commander writes no registry value;
' after a change it takes the new TEMP and TMP for its own process, so programs it starts get them.
Partial Public NotInheritable Class CommanderWindow

    Private Sub AttachTempDirActions()
        AttachPanel("tool.tempdir", Sub(h) ShowTempDir())
    End Sub

    Private Shared Function TempSize(bytes As Long) As String
        Return (bytes / (1024.0 * 1024 * 1024)).ToString("N1", Globalization.CultureInfo.CurrentCulture) & " GB"
    End Function

    Private Sub ShowTempDir()
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) Then
            ShowNote(ActiveHost, TT("sum.noFileDo"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim title = Actions.Find("tool.tempdir").Name(LanguageCode)
        Dim w = ChecksumWindow(title)
        w.SizeToContent = SizeToContent.Height
        w.Width = Math.Min(620, SystemParameters.WorkArea.Width * 0.9)
        w.MaxHeight = SystemParameters.WorkArea.Height * 0.9
        w.ResizeMode = ResizeMode.CanResizeWithGrip

        Dim body As New StackPanel() With {.Margin = New Thickness(12)}
        Dim now As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .FontWeight = FontWeights.Bold}
        Dim drive As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 2, 0, 8)}
        body.Children.Add(now)
        body.Children.Add(drive)
        body.Children.Add(New TextBlock() With {.Text = TT("tmp.drives")})
        Dim list As New ListBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .MaxHeight = 160}
        AutomationProperties.SetName(list, TT("tmp.drives"))
        body.Children.Add(list)
        body.Children.Add(New TextBlock() With {.Text = TT("tmp.target"), .Margin = New Thickness(0, 8, 0, 2)})
        Dim row As New DockPanel()
        Dim choose = MakeButton(TT("tmp.choose"), AddressOf Role)
        DockPanel.SetDock(choose, Dock.Right)
        Dim target As New TextBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"),
                                          .VerticalContentAlignment = VerticalAlignment.Center}
        AutomationProperties.SetName(target, TT("tmp.target"))
        row.Children.Add(choose)
        row.Children.Add(target)
        body.Children.Add(row)
        body.Children.Add(New TextBlock() With {.Text = TT("tmp.note"), .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 0)})
        Dim status As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 0)}
        AutomationProperties.SetLiveSetting(status, AutomationLiveSetting.Polite)
        body.Children.Add(status)
        Dim move = MakeButton(TT("tmp.move"), AddressOf Role)
        Dim restore = MakeButton(TT("tmp.restore"), AddressOf Role)
        Dim openOld = MakeButton(TT("tmp.openOld"), AddressOf Role)
        Dim close = MakeButton(TT("sum.close"), AddressOf Role)
        close.IsCancel = True
        body.Children.Add(ButtonRow(move, restore, openOld, close))
        w.Content = New ScrollViewer() With {.Content = body, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto}

        Dim model As TempDirModel = Nothing
        ' The folder left by the last change here; before a change, the one that would be left.
        Dim oldFolder As String = Nothing
        Dim busy = False
        Dim stopper As New CancellationTokenSource()

        Dim enable As Action =
            Sub()
                move.IsEnabled = Not busy AndAlso model IsNot Nothing AndAlso target.Text.Trim().Length > 0
                restore.IsEnabled = Not busy AndAlso model IsNot Nothing
                choose.IsEnabled = Not busy
                openOld.IsEnabled = If(oldFolder, model?.EffectiveTemp) IsNot Nothing
            End Sub

        ' Reads the state; after a change it also gives this process the new folders.
        Dim load As Func(Of Boolean, String, Task) =
            Async Function(apply As Boolean, said As String)
                busy = True
                enable()
                ' After a change the answer is needed even if the window was closed meanwhile.
                Dim token = If(apply, CancellationToken.None, stopper.Token)
                Dim code = -1
                Dim answer As JsonNode = Nothing
                Try
                    answer = Await Task.Run(Function() Places.RunFileDo(exe, {"tempdir", "--json", "nohist"}, token, TimeSpan.FromMinutes(1), code))
                Catch ex As Exception
                End Try
                model = TempDirModel.Parse(answer)
                list.Items.Clear()
                If model Is Nothing Then
                    now.Text = ""
                    drive.Text = ""
                    status.Text = TF("tmp.unread", Places.ProblemOf(answer, code))
                Else
                    If apply Then
                        If model.EffectiveTemp IsNot Nothing Then Environment.SetEnvironmentVariable("TEMP", model.EffectiveTemp)
                        If model.EffectiveTmp IsNot Nothing Then Environment.SetEnvironmentVariable("TMP", model.EffectiveTmp)
                    End If
                    now.Text = TF("tmp.now", If(model.UserTemp, TF("tmp.notSet", If(model.MachineTemp, "-"))))
                    drive.Text = If(model.DriveRoot Is Nothing, "",
                                    TF("tmp.drive", model.DriveRoot, model.DriveKind, If(model.FreeBytes.HasValue, TempSize(model.FreeBytes.Value), "-")))
                    For Each d In model.Drives
                        list.Items.Add(New ListBoxItem() With {
                            .Content = TF("tmp.driveRow", d.Root, d.Kind, TempSize(d.FreeBytes), TempSize(d.TotalBytes)), .Tag = d.Suggested})
                    Next
                    status.Text = said
                End If
                busy = False
                enable()
            End Function

        Dim change As Func(Of String(), Task) =
            Async Function(command As String())
                Dim before = model?.EffectiveTemp
                busy = True
                enable()
                status.Text = TT("tmp.working")
                Dim code = -1
                Dim answer As JsonNode = Nothing
                Try
                    ' Never cancelled: a stopped run could leave one of the two values written.
                    answer = Await Task.Run(Function() Places.RunFileDo(exe, command, CancellationToken.None, TimeSpan.FromMinutes(2), code))
                Catch ex As Exception
                End Try
                Dim done = code = 0
                If done Then oldFolder = before
                ' A failed run may still have written a value, so the state is read either way.
                Await load(True, If(done, TT("tmp.done"), TempDirModel.ProblemText(answer, code, LanguageCode)))
            End Function

        AddHandler list.SelectionChanged,
            Sub()
                Dim picked = TryCast(list.SelectedItem, ListBoxItem)
                If picked IsNot Nothing Then target.Text = CStr(picked.Tag)
            End Sub
        AddHandler target.TextChanged, Sub() enable()
        AddHandler choose.Click,
            Sub()
                Dim dialog As New Microsoft.Win32.OpenFolderDialog()
                If dialog.ShowDialog(w).GetValueOrDefault() Then target.Text = dialog.FolderName
            End Sub
        AddHandler move.Click,
            Async Sub()
                Dim folder = target.Text.Trim()
                If Not ConfirmPrompt.Ask(w, title, TF("tmp.askMove", folder), TT("tmp.move"), LanguageCode, AddressOf Role) Then Return
                Await change({"tempdir", "set", folder, "--yes", "--json", "nohist"})
            End Sub
        AddHandler restore.Click,
            Async Sub()
                If Not ConfirmPrompt.Ask(w, title, TT("tmp.askRestore"), TT("tmp.restore"), LanguageCode, AddressOf Role) Then Return
                Await change({"tempdir", "restore", "--yes", "--json", "nohist"})
            End Sub
        AddHandler openOld.Click,
            Sub()
                Dim folder = If(oldFolder, model?.EffectiveTemp)
                If folder Is Nothing OrElse Not Directory.Exists(folder) Then Return
                ActiveHost.NavigateTo(folder)
                Activate()
            End Sub
        AddHandler close.Click, Sub() w.Close()
        AddHandler w.Closed, Sub() stopper.Cancel()
        w.Show()
        status.Text = TT("tmp.reading")
        Dim first = load(False, "")
    End Sub

End Class
