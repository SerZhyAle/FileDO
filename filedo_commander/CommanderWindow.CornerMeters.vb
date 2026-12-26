Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading.Tasks
Imports System.Windows.Automation
Imports System.Windows.Threading

' The four corner marks about the computer (FILEDO-0976): network speed, the disk of the active panel,
' processor and memory, and the clock with the battery. The corner beat asks for a reading off the window
' thread; only the marks that are in a corner are measured, and the beat stops with the window hidden.
Partial Public NotInheritable Class CommanderWindow

    ' Below this the network and disk marks show a dash instead of nervous small numbers.
    Private Const QuietSpeed As Double = 100 * 1024

    Private _meters As CornerMeters
    Private _meterReading As New MeterReading()
    Private _meterBusy As Boolean
    ' The short form (icon and one number) is used when there is little room.
    Private _cornerShort As Boolean

    Friend Property StatusReadoutsBar As Border
    Friend Property StatusReadouts As TextBlock

    ' Test seams.
    Friend CornerOpen As Action(Of String) = Sub(target) Process.Start(New ProcessStartInfo(target) With {.UseShellExecute = True})?.Dispose()
    Friend CornerBattery As Func(Of Integer) = Function() CornerMeters.BatteryPercent()
    Friend CornerNow As Func(Of DateTime) = Function() DateTime.Now

    Friend Sub SetMeterReadingForTest(reading As MeterReading)
        _meterReading = If(reading, New MeterReading())
        UpdateReadouts()
    End Sub

    Friend Function MeterWanted() As MeterRequest
        Return New MeterRequest() With {
            .Network = Corners.Mark(CornerSet.NetworkMark) IsNot Nothing OrElse (_options.HasAnyReadout AndAlso _options.ReadoutNetwork),
            .Disk = Corners.Mark(CornerSet.DiskMark) IsNot Nothing,
            .Load = Corners.Mark(CornerSet.LoadMark) IsNot Nothing OrElse (_options.HasAnyReadout AndAlso (_options.ReadoutCpu OrElse _options.ReadoutMemory))}
    End Function

    ' One reading at a time; a slow one (a share that does not answer) only skips beats.
    Private Sub SampleMeters()
        If _meterBusy Then Return
        Dim request = MeterWanted()
        If Not (request.Network OrElse request.Disk OrElse request.Load) Then Return
        If request.Disk Then request.Folder = ActiveHost.View.Folder
        If _meters Is Nothing Then _meters = New CornerMeters()
        Dim meters = _meters
        _meterBusy = True
        Task.Run(Function() meters.Read(request)).ContinueWith(
            Sub(done)
                Dispatcher.BeginInvoke(
                    Sub()
                        _meterBusy = False
                        If done.IsFaulted OrElse Not _cornerTimer.IsEnabled Then Return
                        _meterReading = done.Result
                        UpdateCornerMarks()
                        UpdateReadouts()
                    End Sub, DispatcherPriority.Background)
            End Sub, TaskScheduler.Default)
    End Sub

    Private Sub CleanupMeters()
        Dim meters = _meters
        _meters = Nothing
        ' A reading may still be waiting for a share; the window does not wait for it.
        If meters IsNot Nothing Then Task.Run(Sub() meters.Dispose())
    End Sub

    ' ---- what a mark says ----------------------------------------------------------------------------

    Private Function MeterSpeed(bytesPerSecond As Double) As String
        If bytesPerSecond < QuietSpeed Then Return "-"
        Return SpeedText(bytesPerSecond, CultureFor(LanguageCode))
    End Function

    Private Shared Function Percent(value As Integer) As String
        Return If(value < 0, "-", value.ToString(CultureInfo.InvariantCulture) & "%")
    End Function

    Private Function NetworkMarkText() As (Text As String, Tip As String)
        Dim r = _meterReading
        If Not r.HasNetwork Then Return (ChrW(&H2298).ToString(), TT("corner.network.none"))
        Dim tip = TF("corner.network.tip", MeterSpeed(r.Down), MeterSpeed(r.Up), r.Adapters)
        If _cornerShort Then Return (ChrW(&H2195) & " " & MeterSpeed(Math.Max(r.Down, r.Up)), tip)
        Return (ChrW(&H2193) & " " & MeterSpeed(r.Down) & "  " & ChrW(&H2191) & " " & MeterSpeed(r.Up), tip)
    End Function

    Private Function DiskMarkText() As (Text As String, Tip As String)
        Dim r = _meterReading
        If r.DiskName.Length = 0 Then Return ("-", TT("corner.disk.none"))
        Dim tip = TF("corner.disk.tip", r.DiskDetail, MeterSpeed(r.DiskRead), MeterSpeed(r.DiskWrite))
        If _cornerShort Then Return (r.DiskName & " " & MeterSpeed(Math.Max(r.DiskRead, r.DiskWrite)), tip)
        Return (r.DiskName & "  R " & MeterSpeed(r.DiskRead) & "  W " & MeterSpeed(r.DiskWrite), tip)
    End Function

    Private Function LoadMarkText() As (Text As String, Tip As String)
        Dim r = _meterReading
        Dim tip = TF("corner.load.tip", Percent(r.Cpu), Percent(r.Memory))
        If _cornerShort Then Return ("CPU " & Percent(r.Cpu), tip)
        Return ("CPU " & Percent(r.Cpu) & "  RAM " & Percent(r.Memory), tip)
    End Function

    ' Only in full screen, where the taskbar is covered, unless "always" was chosen.
    Private Function ClockMarkText() As (Text As String, Tip As String)
        If Not _fullScreen AndAlso Not Corners.ClockAlways Then Return Nothing
        Dim now = CornerNow.Invoke()
        Dim text = now.ToString("t", CultureInfo.CurrentCulture)
        Dim tip = now.ToString("D", CultureFor(LanguageCode)) & " " & text
        Dim battery = CornerBattery.Invoke()
        If battery >= 0 Then
            tip &= " - " & TF("corner.clock.battery", Percent(battery))
            If Not _cornerShort Then text &= "  " & If(battery < 15, ChrW(&H26A0) & " ", "") & Percent(battery)
            If _cornerShort AndAlso battery < 15 Then text &= " " & ChrW(&H26A0)
        End If
        Return (text, tip)
    End Function

    ' The widest text a mark can take, so the numbers do not make the bar jump; Nothing: no fixed width.
    Private Function MeterTemplate(mark As String) As String
        Dim speed = SpeedText(888.8 * 1024 * 1024, CultureFor(LanguageCode))
        Select Case mark
            Case CornerSet.NetworkMark
                If _cornerShort Then Return ChrW(&H2195) & " " & speed
                Return ChrW(&H2193) & " " & speed & "  " & ChrW(&H2191) & " " & speed
            Case CornerSet.DiskMark
                If _cornerShort Then Return "W: " & speed
                Return "W:  R " & speed & "  W " & speed
            Case CornerSet.LoadMark
                Return If(_cornerShort, "CPU 100%", "CPU 100%  RAM 100%")
        End Select
        Return Nothing
    End Function

    ' Writes every meter mark in the short or the full form and gives it that form's fixed width.
    Private Sub SetMeterForm(shortForm As Boolean)
        _cornerShort = shortForm
        For Each b In AllCornerButtons()
            Dim item = TryCast(b.Tag, BarItem)
            Dim mark = CornerSet.MarkId(item)
            If mark Is Nothing OrElse Not (CornerSet.IsMeter(mark) OrElse mark = CornerSet.ClockMark) Then Continue For
            UpdateCornerMark(b, item)
            Dim template = MeterTemplate(mark)
            If template Is Nothing Then Continue For
            Dim probe As New Button() With {.Content = template, .FontFamily = FontFamily, .FontSize = FontSize,
                                            .Padding = b.Padding, .BorderThickness = b.BorderThickness}
            Dim style = TryCast(TryFindResource(GetType(Button)), Style)
            If style IsNot Nothing Then probe.Style = style
            probe.Measure(New Size(Double.PositiveInfinity, Double.PositiveInfinity))
            b.MinWidth = probe.DesiredSize.Width
        Next
    End Sub

    ' ---- a click -------------------------------------------------------------------------------------

    Private Sub OpenFromCorner(target As String)
        Try
            CornerOpen.Invoke(target)
        Catch ex As Exception When TypeOf ex Is ComponentModel.Win32Exception OrElse TypeOf ex Is InvalidOperationException
            ShowNote(ActiveHost, ex.Message)
        End Try
    End Sub

    Private Sub ShowClockNote()
        Dim text = CornerNow.Invoke().ToString("D", CultureFor(LanguageCode))
        Dim battery = CornerBattery.Invoke()
        If battery < 0 Then
            ShowNote(ActiveHost, text)
        Else
            ShowNote(ActiveHost, text & " - " & TF("corner.clock.battery", Percent(battery)),
                     TT("corner.clock.power"), Sub() OpenFromCorner("ms-settings:powersleep"))
        End If
    End Sub

    ' ---- optional title-bar and status-bar readouts (FILEDO-1530) ------------------------------------

    Private Function BuildStatusReadoutsBar() As Border
        StatusReadouts = New TextBlock() With {
            .HorizontalAlignment = HorizontalAlignment.Right,
            .VerticalAlignment = VerticalAlignment.Center,
            .TextTrimming = TextTrimming.CharacterEllipsis,
            .Focusable = False
        }
        AutomationProperties.SetName(StatusReadouts, CommanderText.T("readout.bar.name", LanguageCode))
        StatusReadoutsBar = New Border() With {
            .Padding = New Thickness(8, 2, 8, 2),
            .BorderThickness = New Thickness(0, 1, 0, 0),
            .Background = Role("SurfaceRaised"),
            .BorderBrush = Role("Border"),
            .Visibility = Visibility.Collapsed,
            .Focusable = False,
            .Child = StatusReadouts
        }
        DockPanel.SetDock(StatusReadoutsBar, Dock.Bottom)
        Return StatusReadoutsBar
    End Function

    Friend Sub ApplyReadouts()
        If TitleReadouts IsNot Nothing Then
            TitleReadouts.Visibility = If(_options.ReadoutsInTitle, Visibility.Visible, Visibility.Collapsed)
            TitleReadouts.Foreground = If(_look IsNot Nothing, _look.Brush("header.text"), Role("TextPrimary"))
            TitleReadouts.FontFamily = FontFamily
            TitleReadouts.FontSize = FontSize
        End If
        If StatusReadoutsBar IsNot Nothing AndAlso StatusReadouts IsNot Nothing Then
            StatusReadoutsBar.Visibility = If(_options.ReadoutsInStatus, Visibility.Visible, Visibility.Collapsed)
            StatusReadoutsBar.Background = If(_look IsNot Nothing, _look.Brush("keybar.surface"), Role("SurfaceRaised"))
            StatusReadoutsBar.BorderBrush = If(_look IsNot Nothing, _look.Brush("frame"), Role("Border"))
            StatusReadouts.Foreground = If(_look IsNot Nothing, _look.Brush("keybar.text"), Role("TextPrimary"))
            StatusReadouts.FontFamily = FontFamily
            StatusReadouts.FontSize = FontSize
        End If
        UpdateReadouts()
        FitMenuBar()
        ArmCornerBeat()
    End Sub

    Friend Function FormatReadoutsText() As String
        If Not _options.HasAnyReadout Then Return ""
        Dim r = _meterReading
        Dim parts As New List(Of String)(4)
        If _options.ReadoutTime Then parts.Add(CornerNow.Invoke().ToString("g", CultureInfo.CurrentCulture))
        If _options.ReadoutCpu Then parts.Add("CPU " & Percent(r.Cpu))
        If _options.ReadoutMemory Then parts.Add("RAM " & Percent(r.Memory))
        If _options.ReadoutNetwork Then
            If Not r.HasNetwork Then
                parts.Add(ChrW(&H2298).ToString())
            Else
                parts.Add(ChrW(&H2193) & " " & MeterSpeed(r.Down) & " " & ChrW(&H2191) & " " & MeterSpeed(r.Up))
            End If
        End If
        Return String.Join("  |  ", parts)
    End Function

    Friend Function FormatReadoutsTip() As String
        If Not _options.HasAnyReadout Then Return Nothing
        Dim r = _meterReading
        Dim tips As New List(Of String)(3)
        If _options.ReadoutTime Then tips.Add(CornerNow.Invoke().ToString("D", CultureFor(LanguageCode)) & " " & CornerNow.Invoke().ToString("t", CultureInfo.CurrentCulture))
        If _options.ReadoutCpu OrElse _options.ReadoutMemory Then tips.Add(TF("corner.load.tip", Percent(r.Cpu), Percent(r.Memory)))
        If _options.ReadoutNetwork Then
            If Not r.HasNetwork Then
                tips.Add(TT("corner.network.none"))
            Else
                tips.Add(TF("corner.network.tip", MeterSpeed(r.Down), MeterSpeed(r.Up), r.Adapters))
            End If
        End If
        Return String.Join(Environment.NewLine, tips)
    End Function

    Friend Sub UpdateReadouts()
        Dim text = FormatReadoutsText()
        Dim tip = FormatReadoutsTip()
        If TitleReadouts IsNot Nothing AndAlso Not String.Equals(TitleReadouts.Text, text, StringComparison.Ordinal) Then
            TitleReadouts.Text = text
        End If
        If StatusReadouts IsNot Nothing Then
            If Not String.Equals(StatusReadouts.Text, text, StringComparison.Ordinal) Then StatusReadouts.Text = text
            If Not Equals(StatusReadouts.ToolTip, tip) Then StatusReadouts.ToolTip = tip
        End If
    End Sub

End Class
