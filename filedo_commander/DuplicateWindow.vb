Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Interop

' FILEDO-0703: the duplicate review window. The search is a filedo.exe of its own, so the window
' stays usable; Cancel writes its stop file. Layout panels only, ThemePalette role brushes only,
' no exception text on screen.
Public NotInheritable Class DuplicateWindow
    Inherits Window

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _fileDo As Func(Of String)
    Private ReadOnly _submit As Func(Of List(Of String), Boolean)
    Private ReadOnly _planFolder As String

    Private ReadOnly _places As New TextBox() With {.AcceptsReturn = True, .MinLines = 2, .MaxLines = 5,
        .VerticalScrollBarVisibility = ScrollBarVisibility.Auto}
    Private ReadOnly _keepFolder As New TextBox() With {.MinWidth = 220, .Margin = New Thickness(0, 4, 6, 0), .VerticalContentAlignment = VerticalAlignment.Center}
    Private ReadOnly _status As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(8)}
    Private ReadOnly _list As New StackPanel() With {.Margin = New Thickness(8, 0, 8, 0)}
    Private ReadOnly _scan As Button
    Private ReadOnly _cancel As Button
    Private ReadOnly _newest As Button
    Private ReadOnly _oldest As Button
    Private ReadOnly _byFolder As Button
    Private ReadOnly _apply As Button
    Private ReadOnly _previous As Button
    Private ReadOnly _next As Button
    Private ReadOnly _pageText As New TextBlock() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 4, 6, 0)}
    Private _page As Integer

    Private _plan As DuplicatePlan
    Private _stopPath As String
    Private _scanning As Boolean

    ' Groups drawn at once; the others are on the next pages. Apply covers every group.
    Private Const PageSize As Integer = 100

    Public Sub New(role As Func(Of String, Brush), languageCode As String, folders As IEnumerable(Of String),
                   fileDo As Func(Of String), submit As Func(Of List(Of String), Boolean), planFolder As String)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _role = role
        _lang = languageCode
        _fileDo = fileDo
        _submit = submit
        _planFolder = planFolder

        Title = T("dups.title")
        Width = Math.Max(640, SystemParameters.WorkArea.Width * 0.55)
        Height = Math.Max(480, SystemParameters.WorkArea.Height * 0.65)
        MinWidth = 520
        MinHeight = 380
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")

        _places.Text = String.Join(Environment.NewLine, folders)
        _scan = Make("dups.scan", "DupScan", Sub() StartScan())
        _cancel = Make("dups.cancel", "DupCancel", Sub() StopScan())
        _newest = Make("dups.newest", "DupKeepNewest", Sub() Choose(Sub() _plan.KeepByDate(True)))
        _oldest = Make("dups.oldest", "DupKeepOldest", Sub() Choose(Sub() _plan.KeepByDate(False)))
        _byFolder = Make("dups.fromFolder", "DupKeepFolder", Sub() Choose(Sub() _plan.KeepByLocation(_keepFolder.Text)))
        _apply = Make("dups.apply", "DupApply", Sub() ApplyReview())
        _previous = Make("dups.previous", "DupPrevious", Sub() Turn(-1))
        _next = Make("dups.next", "DupNext", Sub() Turn(1))
        For Each box In {_places, _keepFolder}
            box.Background = role("SurfaceSunken")
            box.Foreground = role("TextPrimary")
            box.BorderBrush = role("Border")
            box.CaretBrush = role("TextPrimary")
            box.Padding = New Thickness(4, 2, 4, 2)
        Next
        AutomationProperties.SetAutomationId(_places, "DupPlaces")
        AutomationProperties.SetName(_places, T("dups.places"))
        AutomationProperties.SetAutomationId(_keepFolder, "DupKeepFolderBox")
        AutomationProperties.SetName(_keepFolder, T("dups.fromFolder"))
        AutomationProperties.SetAutomationId(_list, "DupGroups")
        AutomationProperties.SetLiveSetting(_status, AutomationLiveSetting.Polite)

        Dim top As New StackPanel() With {.Margin = New Thickness(8, 8, 8, 0)}
        top.Children.Add(New TextBlock() With {.Text = T("dups.places")})
        top.Children.Add(_places)
        Dim helpButton = CommanderHelp.DialogHelp(Me, CommanderHelpContent.Duplicates, _lang, role)
        helpButton.Margin = New Thickness(0, 4, 6, 0)
        top.Children.Add(Row(_scan, _cancel, helpButton))
        top.Children.Add(Row(_newest, _oldest, _keepFolder, _byFolder))
        Dim bottom = Row(_previous, _pageText, _next, _apply)
        bottom.Margin = New Thickness(8)

        Dim root As New DockPanel()
        DockPanel.SetDock(top, Dock.Top)
        DockPanel.SetDock(_status, Dock.Top)
        DockPanel.SetDock(bottom, Dock.Bottom)
        root.Children.Add(top)
        root.Children.Add(_status)
        root.Children.Add(bottom)
        root.Children.Add(New ScrollViewer() With {.Content = _list, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            .HorizontalScrollBarVisibility = ScrollBarVisibility.Auto})
        Content = root
        AddHandler Closed, Sub() StopScan()
        Refresh()
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    Private Function Make(key As String, automationId As String, click As Action) As Button
        Dim button As New Button() With {.Content = T(key), .Margin = New Thickness(0, 4, 6, 0), .Padding = New Thickness(10, 3, 10, 3),
            .Background = _role("Control"), .Foreground = _role("TextPrimary"), .BorderBrush = _role("Border")}
        AutomationProperties.SetAutomationId(button, automationId)
        AddHandler button.Click, Sub() click()
        Return button
    End Function

    Private Shared Function Row(ParamArray children As UIElement()) As WrapPanel
        Dim panel As New WrapPanel()
        For Each child In children
            panel.Children.Add(child)
        Next
        Return panel
    End Function

    Private Sub Refresh()
        _scan.IsEnabled = Not _scanning
        _cancel.IsEnabled = _scanning
        Dim has = _plan IsNot Nothing AndAlso _plan.Groups.Count > 0
        _newest.IsEnabled = has
        _oldest.IsEnabled = has
        _byFolder.IsEnabled = has
        _apply.IsEnabled = has AndAlso _plan.CanApply
        _previous.IsEnabled = has AndAlso _page > 0
        _next.IsEnabled = has AndAlso (_page + 1) * PageSize < _plan.Groups.Count
        _pageText.Text = If(has, $"{_page + 1} / {(_plan.Groups.Count + PageSize - 1) \ PageSize}", "")
    End Sub

    Private Sub Turn(by As Integer)
        _page += by
        Draw()
    End Sub

    Private Sub Choose(rule As Action)
        If _plan Is Nothing Then Return
        rule()
        Draw()
    End Sub

    Private Sub Draw()
        _list.Children.Clear()
        If _plan IsNot Nothing Then
            Dim number = _page * PageSize
            For Each group In _plan.Groups.Skip(number).Take(PageSize)
                number += 1
                Dim current = group
                _list.Children.Add(New TextBlock() With {.Margin = New Thickness(0, 10, 0, 2), .FontWeight = FontWeights.Bold,
                    .Text = String.Format(T("dups.group"), number, current.Members.Count, current.Members(0).Size.ToString("N0"))})
                For i = 0 To current.Members.Count - 1
                    Dim index = i
                    Dim member = current.Members(i)
                    Dim radio As New RadioButton() With {.GroupName = "dup" & number, .IsChecked = current.Keep = i,
                        .Foreground = _role("TextPrimary"),
                        .Content = New TextBlock() With {.Text = member.Modified.ToString("g") & "    " & member.Path}}
                    AddHandler radio.Checked, Sub()
                                                  current.Keep = index
                                                  Refresh()
                                              End Sub
                    _list.Children.Add(radio)
                Next
            Next
        End If
        Refresh()
    End Sub

    ' FILEDO-0726: the help picture shows a demo plan; no folder is searched for it.
    Friend Sub ShowPlanForCapture(plan As DuplicatePlan)
        _plan = plan
        _status.Text = String.Format(T("dups.found"), plan.Groups.Count, plan.RemovalCount)
        Draw()
    End Sub

    Private Async Sub StartScan()
        Dim folders = _places.Text.Split({vbCr, vbLf}, StringSplitOptions.RemoveEmptyEntries Or StringSplitOptions.TrimEntries)
        Dim exe = _fileDo()
        If folders.Length = 0 OrElse Not folders.All(Function(f) Directory.Exists(f)) Then
            _status.Text = T("dups.badFolder")
            Return
        End If
        If String.IsNullOrEmpty(exe) Then
            _status.Text = T("dups.noFileDo")
            Return
        End If
        Dim id = Guid.NewGuid().ToString("N")
        Dim planPath = Path.Combine(CommanderTemp.Base, "filedo_dups_" & id & ".json")
        _stopPath = Path.Combine(CommanderTemp.Base, "filedo_dups_" & id & ".stop")
        Dim stopPath = _stopPath
        _plan = Nothing
        _page = 0
        _scanning = True
        Draw()
        _status.Text = T("dups.scanning")
        Dim found As DuplicatePlan = Nothing
        Try
            found = Await Task.Run(Function() Scan(exe, folders, planPath, stopPath))
        Catch
            found = Nothing
        Finally
            TryDelete(planPath)
        End Try
        Dim cancelled = File.Exists(stopPath)
        TryDelete(stopPath)
        _scanning = False
        _plan = If(cancelled, Nothing, found)
        If cancelled Then
            _status.Text = T("dups.cancelled")
        ElseIf found Is Nothing Then
            _status.Text = T("dups.failed")
        ElseIf found.Unreadable > 0 Then
            _status.Text = String.Format(T("dups.incomplete"), found.Unreadable)
        ElseIf found.Groups.Count = 0 Then
            _status.Text = T("dups.none")
        Else
            _status.Text = String.Format(T("dups.found"), found.Groups.Count, found.RemovalCount)
        End If
        Draw()
    End Sub

    ' Nothing for a search that did not finish: FileDO writes no plan when it is stopped.
    Private Shared Function Scan(exe As String, folders As String(), planPath As String, stopPath As String) As DuplicatePlan
        Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True,
            .RedirectStandardOutput = True, .RedirectStandardError = True, .RedirectStandardInput = True,
            .WorkingDirectory = CommanderTemp.Base}
        For Each a In DuplicatePlan.ScanArguments(folders, planPath, stopPath)
            info.ArgumentList.Add(a)
        Next
        Using process = Diagnostics.Process.Start(info)
            process.StandardInput.Close()
            Dim output = process.StandardOutput.ReadToEndAsync()
            Dim errors = process.StandardError.ReadToEndAsync()
            process.WaitForExit()
            Task.WaitAll(output, errors)
            If process.ExitCode <> 0 OrElse Not File.Exists(planPath) Then Return Nothing
        End Using
        Return DuplicatePlan.Parse(File.ReadAllText(planPath))
    End Function

    Private Sub StopScan()
        If Not _scanning Then Return
        Try
            File.WriteAllText(_stopPath, "stop")
        Catch
            _status.Text = T("dups.failed")
        End Try
    End Sub

    Private Shared Sub TryDelete(path As String)
        Try
            File.Delete(path)
        Catch ex As IOException
        Catch ex As UnauthorizedAccessException
        End Try
    End Sub

    Private Sub ApplyReview()
        If _plan Is Nothing OrElse Not _plan.CanApply Then Return
        Try
            If _plan.FirstStale() IsNot Nothing Then
                _status.Text = T("dups.stale")
                _plan = Nothing
                Draw()
                Return
            End If
            Directory.CreateDirectory(_planFolder)
            Dim planPath = Path.Combine(_planFolder, "duplicates-" & Guid.NewGuid().ToString("N") & ".plan.json")
            File.WriteAllText(planPath, _plan.ReviewedJson())
            If Not _submit(DuplicatePlan.ApplyArguments(planPath)) Then
                _status.Text = T("dups.failed")
                Return
            End If
        Catch
            _status.Text = T("dups.failed")
            Return
        End Try
        ' One review is one job: a second press has nothing to send.
        _plan = Nothing
        Draw()
        _status.Text = T("dups.sent")
    End Sub
End Class
