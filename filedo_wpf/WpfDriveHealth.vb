Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.Text
Imports System.Text.Json
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports Sza.UiKit.Theme

' Read-only physical drive health telemetry model, bounded CLI probe, and WPF card
' for Drive Info (FILEDO-0295). Displays Windows-reported reliability counters without
' requesting elevation and keeps them clearly separate from FileDO test verdicts.

Public NotInheritable Class DriveHealthData
    Public Property Status As String = "unavailable"
    Public Property Source As String = ""
    Public Property PhysicalDriveNumber As Integer? = Nothing
    Public Property TemperatureC As Integer? = Nothing
    Public Property WearPercent As Integer? = Nothing
    Public Property ReadErrorsTotal As Long? = Nothing
    Public Property ReadErrorsUncorrected As Long? = Nothing
    Public Property WriteErrorsTotal As Long? = Nothing
    Public Property WriteErrorsUncorrected As Long? = Nothing
    Public Property MediaErrors As Long? = Nothing
    Public Property PowerOnHours As Long? = Nothing
    Public Property Message As String = ""
    Public Property Note As String = ""

    Public Function HasAnyCounter() As Boolean
        Return TemperatureC.HasValue OrElse
               WearPercent.HasValue OrElse
               ReadErrorsTotal.HasValue OrElse
               WriteErrorsTotal.HasValue OrElse
               MediaErrors.HasValue OrElse
               PowerOnHours.HasValue
    End Function
End Class

Public NotInheritable Class DriveHealthReport
    Public Const ExpectedSchema As String = "filedo.drive-info"
    Public Const ExpectedVersion As Integer = 1

    Public Property Schema As String = ExpectedSchema
    Public Property Version As Integer = ExpectedVersion
    Public Property Path As String = ""
    Public Property DiskModel As String = ""
    Public Property DiskInterface As String = ""
    Public Property Health As DriveHealthData = New DriveHealthData()

    Public Shared Function Unavailable(drivePath As String) As DriveHealthReport
        Return New DriveHealthReport With {
            .Path = If(drivePath, ""),
            .Health = New DriveHealthData With {
                .Status = "unavailable"
            }
        }
    End Function

    Public Shared Function ParseJson(json As String) As DriveHealthReport
        If String.IsNullOrWhiteSpace(json) Then Return Nothing
        Try
            Using doc = JsonDocument.Parse(json)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return Nothing
                Dim schema = ReadStr(root, "schema")
                Dim ver = ReadNullableInt(root, "version")
                If Not String.Equals(schema, ExpectedSchema, StringComparison.Ordinal) Then Return Nothing
                If Not ver.HasValue OrElse ver.Value <> ExpectedVersion Then Return Nothing

                Dim report As New DriveHealthReport With {
                    .Schema = schema,
                    .Version = ver.Value,
                    .Path = ReadStr(root, "path"),
                    .DiskModel = ReadStr(root, "diskModel"),
                    .DiskInterface = ReadStr(root, "diskInterface"),
                    .Health = New DriveHealthData With {.Status = "not_reported"}
                }

                Dim hEl As JsonElement
                If root.TryGetProperty("health", hEl) AndAlso hEl.ValueKind = JsonValueKind.Object Then
                    Dim h As New DriveHealthData With {
                        .Status = ReadStr(hEl, "status"),
                        .Source = ReadStr(hEl, "source"),
                        .PhysicalDriveNumber = ReadNullableInt(hEl, "physicalDriveNumber"),
                        .TemperatureC = ReadNullableInt(hEl, "temperatureC"),
                        .WearPercent = ReadNullableInt(hEl, "wearPercent"),
                        .ReadErrorsTotal = ReadNullableLong(hEl, "readErrorsTotal"),
                        .ReadErrorsUncorrected = ReadNullableLong(hEl, "readErrorsUncorrected"),
                        .WriteErrorsTotal = ReadNullableLong(hEl, "writeErrorsTotal"),
                        .WriteErrorsUncorrected = ReadNullableLong(hEl, "writeErrorsUncorrected"),
                        .MediaErrors = ReadNullableLong(hEl, "mediaErrors"),
                        .PowerOnHours = ReadNullableLong(hEl, "powerOnHours"),
                        .Message = ReadStr(hEl, "message"),
                        .Note = ReadStr(hEl, "note")
                    }
                    If String.IsNullOrWhiteSpace(h.Status) Then h.Status = "unavailable"
                    report.Health = h
                End If
                Return report
            End Using
        Catch ex As Exception
            ShellLog.Write("parse drive info json", ex)
            Return Nothing
        End Try
    End Function

    Public Shared Function FormatCount(value As Long) As String
        Dim s = value.ToString(CultureInfo.InvariantCulture)
        If s.Length <= 3 Then Return s
        Dim sb As New StringBuilder()
        Dim lead = s.Length Mod 3
        If lead > 0 Then sb.Append(s.Substring(0, lead))
        For i = lead To s.Length - 1 Step 3
            If sb.Length > 0 Then sb.Append(" "c)
            sb.Append(s.Substring(i, 3))
        Next
        Return sb.ToString()
    End Function

    Private Shared Function ReadStr(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

    Private Shared Function ReadNullableInt(obj As JsonElement, name As String) As Integer?
        Dim el As JsonElement
        Dim v As Integer
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt32(v) Then
            Return v
        End If
        Return Nothing
    End Function

    Private Shared Function ReadNullableLong(obj As JsonElement, name As String) As Long?
        Dim el As JsonElement
        Dim v As Long
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt64(v) Then
            Return v
        End If
        Return Nothing
    End Function
End Class

Public Module DriveHealthProbe

    Friend Enabled As Boolean = True
    Public Const TimeoutMs As Integer = 4500

    Public Function NormalizeDriveToken(target As String) As String
        If String.IsNullOrWhiteSpace(target) Then Return ""
        Dim t = target.Trim().TrimEnd("\"c, "/"c)
        If TargetPath.IsDriveToken(t) Then Return t.ToUpperInvariant()
        Return ""
    End Function

    Public Function Query(driveToken As String) As DriveHealthReport
        Dim norm = NormalizeDriveToken(driveToken)
        If Not Enabled OrElse norm = "" Then Return DriveHealthReport.Unavailable(norm)
        Try
            Dim psi = CliRunner.NewStartInfo(
                CliRunner.LocateCLI(),
                ArgQuoting.JoinArgs(New String() {"--no-history", norm, "info", "json"}),
                CliRunner.GetAppDataDir(),
                False)
            Dim sb As New StringBuilder()
            Dim gate As New Object()
            Using p As New Process With {.StartInfo = psi}
                AddHandler p.OutputDataReceived,
                    Sub(s, e)
                        If e.Data Is Nothing Then Return
                        SyncLock gate
                            sb.AppendLine(e.Data)
                        End SyncLock
                    End Sub
                AddHandler p.ErrorDataReceived, Sub(s, e)
                                                End Sub
                p.Start()
                ChildJob.Assign(p)
                p.BeginOutputReadLine()
                p.BeginErrorReadLine()
                Try
                    p.StandardInput.Close()
                Catch
                End Try
                If Not p.WaitForExit(TimeoutMs) Then
                    Try
                        p.Kill()
                    Catch
                    End Try
                    Return DriveHealthReport.Unavailable(norm)
                End If
                p.WaitForExit()
                Dim text As String
                SyncLock gate
                    text = sb.ToString()
                End SyncLock
                Dim parsed = DriveHealthReport.ParseJson(text)
                If parsed IsNot Nothing Then Return parsed
                Return DriveHealthReport.Unavailable(norm)
            End Using
        Catch ex As Exception
            ShellLog.Write("read drive health counters", ex)
            Return DriveHealthReport.Unavailable(norm)
        End Try
    End Function

End Module

Public NotInheritable Class WpfDriveHealthPanel
    Inherits Border

    Private ReadOnly _dict As Dictionary(Of String, String)
    Private ReadOnly _headerLabel As TextBlock
    Private ReadOnly _modelLabel As TextBlock
    Private ReadOnly _statusLabel As TextBlock
    Private ReadOnly _rowsGrid As Grid
    Private ReadOnly _noteLabel As TextBlock
    Private _hasReport As Boolean = False
    Private _currentStatus As String = ""
    ' FILEDO-1067: "Safely remove" for a drive that can be taken out.
    Private ReadOnly _eject As New SafeRemovePanel()

    Public Sub New(dict As Dictionary(Of String, String))
        _dict = dict

        BorderThickness = New Thickness(1)
        CornerRadius = New CornerRadius(6)
        Padding = New Thickness(16, 12, 16, 12)
        Margin = New Thickness(0, 0, 0, 12)
        UseLayoutRounding = True
        SnapsToDevicePixels = True
        Visibility = Visibility.Collapsed
        SetResourceReference(Border.BackgroundProperty, ThemeResources.Key("SurfaceRaised"))
        SetResourceReference(Border.BorderBrushProperty, ThemeResources.Key("Border"))
        AutomationProperties.SetAutomationId(Me, "drive-info:health")

        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}

        _headerLabel = WpfControlKit.MakeStepHeader(L("shell_drive_health_title"))
        _modelLabel = WpfControlKit.MakeLabel("", "TextMuted")
        _modelLabel.Visibility = Visibility.Collapsed

        _statusLabel = WpfControlKit.MakeLabel("", "TextPrimary")
        _statusLabel.Visibility = Visibility.Collapsed

        _rowsGrid = New Grid() With {
            .Margin = New Thickness(0, 2, 0, 4),
            .Visibility = Visibility.Collapsed
        }
        _rowsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})
        _rowsGrid.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})

        _noteLabel = WpfControlKit.MakeLabel(L("shell_drive_health_note"), "TextMuted")
        _noteLabel.FontSize = 11.5
        _noteLabel.Margin = New Thickness(0, 6, 0, 0)

        stack.Children.Add(_headerLabel)
        stack.Children.Add(_modelLabel)
        stack.Children.Add(_statusLabel)
        stack.Children.Add(_rowsGrid)
        stack.Children.Add(_noteLabel)
        stack.Children.Add(_eject)
        Child = stack
    End Sub

    Private Function L(key As String) As String
        Dim v As String = Nothing
        If _dict IsNot Nothing AndAlso _dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Public ReadOnly Property HasReport As Boolean
        Get
            Return _hasReport
        End Get
    End Property

    Public Sub Clear()
        _hasReport = False
        _currentStatus = ""
        _modelLabel.Text = ""
        _modelLabel.Visibility = Visibility.Collapsed
        _statusLabel.Text = ""
        _statusLabel.Visibility = Visibility.Collapsed
        _rowsGrid.Children.Clear()
        _rowsGrid.RowDefinitions.Clear()
        _rowsGrid.Visibility = Visibility.Collapsed
        _eject.ShowFor("")
        Visibility = Visibility.Collapsed
    End Sub

    Public Sub SetLoading(driveToken As String)
        _hasReport = False
        _currentStatus = "loading"
        _eject.ShowFor(driveToken)
        _modelLabel.Text = ""
        _modelLabel.Visibility = Visibility.Collapsed
        _rowsGrid.Children.Clear()
        _rowsGrid.RowDefinitions.Clear()
        _rowsGrid.Visibility = Visibility.Collapsed
        _statusLabel.Text = L("shell_drive_health_loading")
        _statusLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextMuted"))
        _statusLabel.Visibility = Visibility.Visible
        Visibility = Visibility.Visible
    End Sub

    Public Sub SetReport(report As DriveHealthReport)
        If report Is Nothing OrElse report.Health Is Nothing Then
            SetReport(DriveHealthReport.Unavailable(""))
            Return
        End If

        _hasReport = True
        Dim h = report.Health
        _currentStatus = If(h.Status, "unavailable").ToLowerInvariant()

        Dim subtitleParts As New List(Of String)()
        If Not String.IsNullOrWhiteSpace(report.DiskModel) Then subtitleParts.Add(report.DiskModel.Trim())
        If Not String.IsNullOrWhiteSpace(report.DiskInterface) Then subtitleParts.Add(report.DiskInterface.Trim().ToUpperInvariant())
        If subtitleParts.Count > 0 Then
            _modelLabel.Text = String.Join(" - ", subtitleParts)
            _modelLabel.Visibility = Visibility.Visible
        Else
            _modelLabel.Text = ""
            _modelLabel.Visibility = Visibility.Collapsed
        End If

        _rowsGrid.Children.Clear()
        _rowsGrid.RowDefinitions.Clear()

        If _currentStatus = "ok" AndAlso h.HasAnyCounter() Then
            _statusLabel.Text = ""
            _statusLabel.Visibility = Visibility.Collapsed

            Dim unavail = L("shell_drive_health_field_unavail")
            Dim tempVal = If(h.TemperatureC.HasValue,
                             Localization.Format(L("shell_drive_health_temp_fmt"), h.TemperatureC.Value),
                             unavail)
            Dim wearVal = If(h.WearPercent.HasValue,
                             Localization.Format(L("shell_drive_health_wear_fmt"), h.WearPercent.Value),
                             unavail)
            Dim readVal = FormatErrors(h.ReadErrorsTotal, h.ReadErrorsUncorrected, unavail)
            Dim writeVal = FormatErrors(h.WriteErrorsTotal, h.WriteErrorsUncorrected, unavail)
            Dim hoursVal = If(h.PowerOnHours.HasValue,
                              Localization.Format(L("shell_drive_health_hours_fmt"), DriveHealthReport.FormatCount(h.PowerOnHours.Value)),
                              unavail)

            AddCounterRow(L("shell_drive_health_lbl_temp"), tempVal, h.TemperatureC.HasValue)
            AddCounterRow(L("shell_drive_health_lbl_wear"), wearVal, h.WearPercent.HasValue)
            AddCounterRow(L("shell_drive_health_lbl_read_err"), readVal, h.ReadErrorsTotal.HasValue)
            AddCounterRow(L("shell_drive_health_lbl_write_err"), writeVal, h.WriteErrorsTotal.HasValue)
            If h.MediaErrors.HasValue Then
                AddCounterRow(L("shell_drive_health_lbl_media_err"), DriveHealthReport.FormatCount(h.MediaErrors.Value), True)
            End If
            AddCounterRow(L("shell_drive_health_lbl_hours"), hoursVal, h.PowerOnHours.HasValue)
            _rowsGrid.Visibility = Visibility.Visible
        Else
            _rowsGrid.Visibility = Visibility.Collapsed
            Select Case _currentStatus
                Case "not_reported"
                    _statusLabel.Text = L("shell_drive_health_not_reported")
                    _statusLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key("TextMuted"))
                Case "requires_admin"
                    _statusLabel.Text = L("shell_drive_health_requires_admin")
                    _statusLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk("Warning")))
                Case Else
                    _statusLabel.Text = L("shell_drive_health_unavailable")
                    _statusLabel.SetResourceReference(TextBlock.ForegroundProperty, ThemeResources.Key(WpfControlKit.TextInk("Warning")))
            End Select
            _statusLabel.Visibility = Visibility.Visible
        End If

        Visibility = Visibility.Visible
    End Sub

    Private Function FormatErrors(total As Long?, uncorrected As Long?, unavail As String) As String
        If Not total.HasValue Then Return unavail
        Dim totalText = DriveHealthReport.FormatCount(total.Value)
        If uncorrected.HasValue AndAlso uncorrected.Value > 0 Then
            Return Localization.Format(L("shell_drive_health_err_uncorr_fmt"), totalText, DriveHealthReport.FormatCount(uncorrected.Value))
        End If
        Return totalText
    End Function

    Private Sub AddCounterRow(labelText As String, valueText As String, hasValue As Boolean)
        Dim rowIndex = _rowsGrid.RowDefinitions.Count
        _rowsGrid.RowDefinitions.Add(New RowDefinition() With {.Height = GridLength.Auto})

        Dim lbl = WpfControlKit.MakeLabel(labelText & ":", "TextMuted")
        lbl.Margin = New Thickness(0, 1, 14, 1)
        Grid.SetRow(lbl, rowIndex)
        Grid.SetColumn(lbl, 0)

        Dim val = WpfControlKit.MakeLabel(valueText, If(hasValue, "TextPrimary", "TextMuted"), bold:=hasValue)
        val.Margin = New Thickness(0, 1, 0, 1)
        Grid.SetRow(val, rowIndex)
        Grid.SetColumn(val, 1)

        _rowsGrid.Children.Add(lbl)
        _rowsGrid.Children.Add(val)
    End Sub

    ' ---- Test seams for Phase3Harness ----

    Friend ReadOnly Property CurrentStatusForTest As String
        Get
            Return _currentStatus
        End Get
    End Property

    Friend ReadOnly Property StatusTextForTest As String
        Get
            Return If(_statusLabel.Visibility = Visibility.Visible, _statusLabel.Text, "")
        End Get
    End Property

    Friend ReadOnly Property RowsCountForTest As Integer
        Get
            Return If(_rowsGrid.Visibility = Visibility.Visible, _rowsGrid.RowDefinitions.Count, 0)
        End Get
    End Property

    Friend ReadOnly Property NoteTextForTest As String
        Get
            Return _noteLabel.Text
        End Get
    End Property

    Friend Function RowSummaryForTest() As String
        If _rowsGrid.Visibility <> Visibility.Visible Then Return ""
        Dim parts As New List(Of String)()
        For Each el As UIElement In _rowsGrid.Children
            Dim tb = TryCast(el, TextBlock)
            If tb IsNot Nothing Then parts.Add(tb.Text)
        Next
        Return String.Join(" ", parts)
    End Function

End Class
