Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Interop

' FILEDO-0911: the side-by-side comparison of the two panel folders. The comparison is a
' filedo.exe of its own, so the window stays usable; Cancel writes its stop file. The window
' changes no file: Synchronize (FILEDO-0912) hands the chosen plan to Commander, which runs it
' as one FileDO job. Layout panels only, ThemePalette role brushes only.
Public NotInheritable Class SyncWindow
    Inherits Window

    Private ReadOnly _lang As String
    Private ReadOnly _role As Func(Of String, Brush)
    Private ReadOnly _fileDo As Func(Of String)
    Private ReadOnly _left As String
    Private ReadOnly _right As String

    Private ReadOnly _quick As CheckBox
    Private ReadOnly _recurse As CheckBox
    Private ReadOnly _compare As Button
    Private ReadOnly _cancel As Button
    Private ReadOnly _run As Button
    Private ReadOnly _previous As Button
    Private ReadOnly _next As Button
    Private ReadOnly _filters As New List(Of RadioButton)()
    Private ReadOnly _status As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(8)}
    Private ReadOnly _counts As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(8, 0, 8, 4), .FontWeight = FontWeights.Bold}
    Private ReadOnly _list As New StackPanel() With {.Margin = New Thickness(8, 0, 8, 0)}
    Private ReadOnly _pageText As New TextBlock() With {.VerticalAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 4, 6, 0)}

    Private _plan As SyncPlan
    Private _filter As SyncFilter = SyncFilter.All
    Private _page As Integer
    Private _stopPath As String
    Private _scanning As Boolean
    ' The plan was handed over: it runs once, another run needs a new comparison.
    Private _sent As Boolean

    ' FILEDO-0912: takes the chosen plan to run it; set by Commander.
    Friend Property Synchronize As Action(Of SyncPlan, SyncWindow)

    Friend ReadOnly Property QuickDefaultChecked As Boolean
        Get
            Return _quick.IsChecked.GetValueOrDefault()
        End Get
    End Property

    Friend ReadOnly Property RecurseDefaultChecked As Boolean
        Get
            Return _recurse.IsChecked.GetValueOrDefault()
        End Get
    End Property

    ' Rows drawn at once; the others are on the next pages. The counts cover every row.
    Private Const PageSize As Integer = 200

    Public Sub New(role As Func(Of String, Brush), languageCode As String, leftFolder As String, rightFolder As String,
                   fileDo As Func(Of String), Optional defaultQuick As Boolean = False, Optional defaultRecurse As Boolean = False)
        FlatButtons.Dress(Me)
        AddHandler SourceInitialized, Sub() ThemePalette.ApplyTitleBar(New WindowInteropHelper(Me).Handle, ThemePalette.ResolveIsDark())
        _role = role
        _lang = languageCode
        _fileDo = fileDo
        _left = leftFolder
        _right = rightFolder

        Title = T("sync.title")
        Width = Math.Max(760, SystemParameters.WorkArea.Width * 0.7)
        Height = Math.Max(480, SystemParameters.WorkArea.Height * 0.7)
        MinWidth = 620
        MinHeight = 380
        WindowStartupLocation = WindowStartupLocation.CenterOwner
        Background = role("SurfaceWindow")
        Foreground = role("TextPrimary")

        _quick = Check("sync.quick", "SyncQuick")
        _quick.IsChecked = defaultQuick
        _recurse = Check("sync.recurse", "SyncRecurse")
        _recurse.IsChecked = defaultRecurse
        _compare = Make("sync.compare", "SyncCompare", Sub() StartScan())
        _cancel = Make("sync.cancel", "SyncCancel", Sub() StopScan())
        _run = Make("sync.run", "SyncRun", Sub() HandOver())
        _previous = Make("sync.previous", "SyncPrevious", Sub() Turn(-1))
        _next = Make("sync.next", "SyncNext", Sub() Turn(1))
        AutomationProperties.SetLiveSetting(_status, AutomationLiveSetting.Polite)
        AutomationProperties.SetAutomationId(_counts, "SyncCounts")

        Dim filterRow As New WrapPanel()
        For Each choice In {SyncFilter.All, SyncFilter.Differences, SyncFilter.Unresolved, SyncFilter.Deletions}
            Dim current = choice
            Dim radio As New RadioButton() With {.Content = T("sync.filter." & choice.ToString().ToLowerInvariant()),
                .GroupName = "syncFilter", .IsChecked = choice = _filter, .Margin = New Thickness(0, 4, 12, 0),
                .Foreground = role("TextPrimary")}
            AutomationProperties.SetAutomationId(radio, "SyncFilter" & choice.ToString())
            AddHandler radio.Checked, Sub()
                                          _filter = current
                                          _page = 0
                                          Draw()
                                      End Sub
            _filters.Add(radio)
            filterRow.Children.Add(radio)
        Next

        Dim top As New StackPanel() With {.Margin = New Thickness(8, 8, 8, 0)}
        top.Children.Add(New TextBlock() With {.Text = String.Format(T("sync.left"), leftFolder), .TextWrapping = TextWrapping.Wrap})
        top.Children.Add(New TextBlock() With {.Text = String.Format(T("sync.right"), rightFolder), .TextWrapping = TextWrapping.Wrap})
        Dim helpButton = CommanderHelp.DialogHelp(Me, CommanderHelpContent.CompareFolders, _lang, role)
        helpButton.Margin = New Thickness(0, 4, 6, 0)
        top.Children.Add(Line(_quick, _recurse, _compare, _cancel, _run, helpButton))
        top.Children.Add(filterRow)
        Dim bottom = Line(_previous, _pageText, _next)
        bottom.Margin = New Thickness(8)

        Dim root As New DockPanel()
        For Each part In {CType(top, UIElement), _status, _counts}
            DockPanel.SetDock(part, Dock.Top)
            root.Children.Add(part)
        Next
        DockPanel.SetDock(bottom, Dock.Bottom)
        root.Children.Add(bottom)
        root.Children.Add(New ScrollViewer() With {.Content = _list, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto})
        Content = root
        AddHandler Closed, Sub() StopScan()
        AddHandler Loaded, Sub() StartScan()
        Refresh()
    End Sub

    Private Function T(key As String) As String
        Return CommanderText.T(key, _lang)
    End Function

    Private Function Check(key As String, automationId As String) As CheckBox
        Dim box As New CheckBox() With {.Content = T(key), .Margin = New Thickness(0, 4, 12, 0),
            .VerticalAlignment = VerticalAlignment.Center, .Foreground = _role("TextPrimary")}
        AutomationProperties.SetAutomationId(box, automationId)
        Return box
    End Function

    Private Function Make(key As String, automationId As String, click As Action) As Button
        Dim button As New Button() With {.Content = T(key), .Margin = New Thickness(0, 4, 6, 0), .Padding = New Thickness(10, 3, 10, 3),
            .Background = _role("Control"), .Foreground = _role("TextPrimary"), .BorderBrush = _role("Border")}
        AutomationProperties.SetAutomationId(button, automationId)
        AddHandler button.Click, Sub() click()
        Return button
    End Function

    Private Shared Function Line(ParamArray children As UIElement()) As WrapPanel
        Dim panel As New WrapPanel()
        For Each child In children
            panel.Children.Add(child)
        Next
        Return panel
    End Function

    Private Sub Refresh()
        _compare.IsEnabled = Not _scanning
        _quick.IsEnabled = Not _scanning
        _recurse.IsEnabled = Not _scanning
        _cancel.IsEnabled = _scanning
        _run.IsEnabled = Not _scanning AndAlso Not _sent AndAlso _plan IsNot Nothing AndAlso _plan.HasWork
        _list.IsEnabled = Not _sent
        Dim shown = If(_plan Is Nothing, 0, _plan.Shown(_filter).Count)
        _previous.IsEnabled = _page > 0
        _next.IsEnabled = (_page + 1) * PageSize < shown
        _pageText.Text = If(shown > 0, $"{_page + 1} / {(shown + PageSize - 1) \ PageSize}", "")
        _counts.Text = If(_plan Is Nothing, "", String.Format(T("sync.counts"),
            _plan.Count(SyncPlan.CopyRight), _plan.Count(SyncPlan.CopyLeft),
            _plan.Count(SyncPlan.DeleteLeft), _plan.Count(SyncPlan.DeleteRight), _plan.Count(SyncPlan.Unresolved)))
    End Sub

    ' FILEDO-0726: the help picture shows a demo plan; no folder is compared for it.
    Friend Sub ShowPlanForCapture(plan As SyncPlan)
        _plan = plan
        _status.Text = String.Format(T("sync.found"), plan.Rows.Count)
        Draw()
    End Sub

    Private Sub HandOver()
        If Not _run.IsEnabled OrElse Synchronize Is Nothing Then Return
        _sent = True
        _status.Text = T("sync.sent")
        Refresh()
        Synchronize.Invoke(_plan, Me)
    End Sub

    ' How the job ended: a key of SyncTexts.
    Friend Sub JobEnded(key As String)
        _status.Text = T(key)
    End Sub

    ' FileDO did not take the job: the same plan may be handed over again.
    Friend Sub JobNotStarted()
        _sent = False
        _status.Text = T("sync.jobFailed")
        Refresh()
    End Sub

    Private Sub Turn(by As Integer)
        _page += by
        Draw()
    End Sub

    ' Name | left side | direction | right side.
    Private Shared Function Cells(name As UIElement, left As UIElement, direction As UIElement, right As UIElement) As Grid
        Dim grid As New Grid() With {.Margin = New Thickness(0, 1, 0, 1)}
        Dim widths = {New GridLength(3, GridUnitType.Star), New GridLength(2, GridUnitType.Star),
                      New GridLength(190), New GridLength(2, GridUnitType.Star)}
        Dim cell = {name, left, direction, right}
        For i = 0 To cell.Length - 1
            grid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = widths(i)})
            Grid.SetColumn(cell(i), i)
            grid.Children.Add(cell(i))
        Next
        Return grid
    End Function

    Private Shared Function Words(text As String) As TextBlock
        Return New TextBlock() With {.Text = text, .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 0, 8, 0),
            .VerticalAlignment = VerticalAlignment.Center}
    End Function

    Private Function SideText(size As Long?, modified As DateTime?) As String
        Return If(size.HasValue, $"{size.Value:N0}  {modified.Value:g}", T("sync.absent"))
    End Function

    Private Sub Draw()
        _list.Children.Clear()
        If _plan IsNot Nothing AndAlso _plan.Rows.Count > 0 Then
            _list.Children.Add(Cells(Words(T("sync.col.name")), Words(T("sync.col.left")),
                                     Words(T("sync.col.direction")), Words(T("sync.col.right"))))
            For Each row In _plan.Shown(_filter).Skip(_page * PageSize).Take(PageSize)
                _list.Children.Add(RowView(row))
            Next
        End If
        Refresh()
    End Sub

    Private Function RowView(row As SyncRow) As Grid
        Dim button As New Button() With {.Padding = New Thickness(6, 1, 6, 1), .Margin = New Thickness(0, 0, 8, 0),
            .Background = _role("Control"), .BorderBrush = _role("Border"), .IsEnabled = row.Choices.Length > 1}
        AutomationProperties.SetAutomationId(button, "SyncDirection")
        Dim show = Sub()
                       Dim text = T("sync.dir." & row.Action)
                       button.Content = text
                       ' An unchosen row stands out: it is not selected for anything.
                       button.Foreground = _role(If(row.Action = SyncPlan.Unresolved, "Warning",
                                                    If(row.Action = SyncPlan.DeleteLeft OrElse row.Action = SyncPlan.DeleteRight, "Danger", "TextPrimary")))
                       AutomationProperties.SetName(button, row.RelPath & ": " & text)
                   End Sub
        AddHandler button.Click, Sub()
                                     row.NextChoice()
                                     show()
                                     ' The row stays where it is until the filter or the page is changed.
                                     Refresh()
                                 End Sub
        show()
        Dim name = row.RelPath & "  -  " & T("sync.result." & row.Result)
        Dim label = Words(name)
        If row.Problem.Length > 0 Then label.ToolTip = row.Problem
        Return Cells(label, Words(SideText(row.LeftSize, row.LeftModified)), button, Words(SideText(row.RightSize, row.RightModified)))
    End Function

    Private Async Sub StartScan()
        If _scanning Then Return
        Dim exe = _fileDo()
        _plan = Nothing
        _sent = False
        _page = 0
        If Not Directory.Exists(_left) OrElse Not Directory.Exists(_right) Then
            _status.Text = T("sync.badFolder")
        ElseIf SyncPlan.Overlapping(_left, _right) Then
            _status.Text = T("sync.overlap")
        ElseIf String.IsNullOrEmpty(exe) Then
            _status.Text = T("sync.noFileDo")
        Else
            Dim id = Guid.NewGuid().ToString("N")
            Dim planPath = Path.Combine(CommanderTemp.Base, "filedo_sync_" & id & ".json")
            _stopPath = Path.Combine(CommanderTemp.Base, "filedo_sync_" & id & ".stop")
            Dim stopPath = _stopPath
            Dim arguments = SyncPlan.ScanArguments(_left, _right, _quick.IsChecked.GetValueOrDefault(), _recurse.IsChecked.GetValueOrDefault(), planPath, stopPath)
            _scanning = True
            Draw()
            _status.Text = T("sync.scanning")
            Dim found As SyncPlan = Nothing
            Try
                found = Await Task.Run(Function() Scan(exe, arguments, planPath))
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
                _status.Text = T("sync.cancelled")
            ElseIf found Is Nothing Then
                _status.Text = T("sync.failed")
            ElseIf found.Rows.Count = 0 Then
                _status.Text = T("sync.empty")
            Else
                _status.Text = String.Format(T("sync.found"), found.Rows.Count)
            End If
        End If
        Draw()
    End Sub

    ' Nothing when no plan was written. A plan with unproven rows ends non-zero and is still shown.
    Private Shared Function Scan(exe As String, arguments As List(Of String), planPath As String) As SyncPlan
        Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True,
            .RedirectStandardOutput = True, .RedirectStandardError = True, .RedirectStandardInput = True,
            .WorkingDirectory = CommanderTemp.Base}
        For Each a In arguments
            info.ArgumentList.Add(a)
        Next
        Using process = Diagnostics.Process.Start(info)
            process.StandardInput.Close()
            Dim output = process.StandardOutput.ReadToEndAsync()
            Dim errors = process.StandardError.ReadToEndAsync()
            process.WaitForExit()
            Task.WaitAll(output, errors)
        End Using
        If Not File.Exists(planPath) Then Return Nothing
        Return SyncPlan.Parse(File.ReadAllText(planPath))
    End Function

    Private Sub StopScan()
        If Not _scanning Then Return
        Try
            File.WriteAllText(_stopPath, "stop")
        Catch
            _status.Text = T("sync.failed")
        End Try
    End Sub

    Private Shared Sub TryDelete(path As String)
        Try
            File.Delete(path)
        Catch ex As IOException
        Catch ex As UnauthorizedAccessException
        End Try
    End Sub
End Class
