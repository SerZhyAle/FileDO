Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Linq
Imports System.Text
Imports System.Text.Json
Imports System.Windows
Imports System.Windows.Controls

' The verdict card of a new-drive checkup (FILEDO-1293). The run is asked for "report <file>.card",
' FileDO's own JSON with the members of data.checkup and both shareable renderings.
Public NotInheritable Class CheckupCard

    Private Const Ext As String = ".card"

    Public Property Verdict As String = ""
    Public Property Reason As String = ""
    Public Property Mode As String = ""
    Public Property DriveLetter As String = ""
    Public Property Model As String = ""
    Public Property SerialNumber As String = ""
    Public Property AdvertisedBytes As Double
    Public Property VerifiedBytes As Double
    Public Property WriteMBps As Double
    Public Property ReadMBps As Double
    Public Property HealthSummary As String = ""
    Public Property ReportText As String = ""
    Public Property ReportHtml As String = ""
    Public Property WasStopped As Boolean

    Private ReadOnly Property Stopped As Boolean
        Get
            Return WasStopped OrElse Reason = "the run was stopped"
        End Get
    End Property

    Public ReadOnly Property VerdictKey As String
        Get
            Select Case Verdict
                Case "Trustworthy" : Return "shell_checkup_trustworthy"
                Case "Fake capacity" : Return "shell_checkup_fake"
                Case "Worn or failing" : Return "shell_checkup_worn"
            End Select
            Return "shell_checkup_unverified"
        End Get
    End Property

    Public ReadOnly Property Role As String
        Get
            Select Case Verdict
                Case "Trustworthy" : Return "Success"
                Case "Fake capacity" : Return "Danger"
            End Select
            Return "Warning"
        End Get
    End Property

    Public ReadOnly Property GlyphId As String
        Get
            Select Case Role
                Case "Success" : Return "status.ok"
                Case "Danger" : Return "status.error"
            End Select
            Return "status.warning"
        End Get
    End Property

    Public ReadOnly Property NeedsFullHint As Boolean
        Get
            Return Mode = "quick" AndAlso VerdictKey = "shell_checkup_unverified" AndAlso Not Stopped
        End Get
    End Property

    ' A finished run with nothing left to read on the drive; a fake verdict keeps its evidence there.
    Public Function MayOfferRemoval(filesLeft As Integer) As Boolean
        Return Not Stopped AndAlso Verdict <> "Fake capacity" AndAlso filesLeft = 0
    End Function

    ' Adds the card request to the arguments of a run.
    Public Shared Sub AskFor(args As List(Of String))
        Dim file As String
        Try
            file = Path.Combine(CliRunner.GetRunsDir(), "checkup-" & Guid.NewGuid().ToString("N") & Ext)
        Catch ex As Exception
            ShellLog.Write("prepare the checkup card path", ex)
            Return
        End Try
        args.Add("report")
        args.Add(file)
    End Sub

    ' Takes the request out again: history and "run again" keep the person's own command.
    Public Shared Sub Unask(args As List(Of String))
        Dim n = args.Count
        If n >= 2 AndAlso args(n - 2) = "report" AndAlso args(n - 1).EndsWith(Ext, StringComparison.OrdinalIgnoreCase) Then
            args.RemoveRange(n - 2, 2)
        End If
    End Sub

    ' Reads and deletes the card a run was asked for; Nothing when the run wrote none.
    Public Shared Function TakeFrom(args As IEnumerable(Of String)) As CheckupCard
        If args Is Nothing OrElse Not args.Contains("checkup") Then Return Nothing
        Dim file = args.LastOrDefault(Function(a) a.EndsWith(Ext, StringComparison.OrdinalIgnoreCase))
        If file Is Nothing OrElse Not IO.File.Exists(file) Then Return Nothing
        Try
            Return Parse(IO.File.ReadAllText(file, Encoding.UTF8))
        Catch ex As Exception
            ShellLog.Write("read the checkup card", ex)
            Return Nothing
        Finally
            Try
                IO.File.Delete(file)
            Catch
            End Try
        End Try
    End Function

    Public Shared Function Parse(json As String) As CheckupCard
        Using doc = JsonDocument.Parse(json)
            Dim root = doc.RootElement
            Dim text = Function(name As String) As String
                           Dim el As JsonElement
                           Return If(root.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String, el.GetString(), "")
                       End Function
            Dim number = Function(name As String) As Double
                             Dim el As JsonElement
                             Return If(root.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number, el.GetDouble(), 0.0)
                         End Function
            Dim stopEl As JsonElement
            Return New CheckupCard With {
                .WasStopped = root.TryGetProperty("stopped", stopEl) AndAlso stopEl.ValueKind = JsonValueKind.True,
                .Verdict = text("verdict"), .Reason = text("reason"), .Mode = text("mode"),
                .DriveLetter = text("driveLetter"), .Model = text("model"), .SerialNumber = text("serialNumber"),
                .AdvertisedBytes = number("advertisedBytes"), .VerifiedBytes = number("verifiedBytes"),
                .WriteMBps = number("writeMBps"), .ReadMBps = number("readMBps"),
                .HealthSummary = text("healthSummary"),
                .ReportText = text("reportText"), .ReportHtml = text("reportHtml")}
        End Using
    End Function
End Class

' The card's lines, "Save report" and, when the drive may be taken out, "Safely remove".
Public NotInheritable Class CheckupCardPanel
    Inherits StackPanel

    Private ReadOnly _lines As New StackPanel()
    Private ReadOnly _save As New Button() With {.HorizontalAlignment = HorizontalAlignment.Left,
        .Padding = New Thickness(12, 3, 12, 3), .Margin = New Thickness(0, 6, 0, 0)}
    Private ReadOnly _saveAnswer As New TextBlock() With {.TextWrapping = TextWrapping.Wrap}
    Private ReadOnly _remove As New SafeRemovePanel()
    Private _shown As CliRunResult

    Public Sub New()
        Visibility = Visibility.Collapsed
        Children.Add(_lines)
        Children.Add(_save)
        Children.Add(_saveAnswer)
        Children.Add(_remove)
        AddHandler _save.Click, Sub() SaveReport()
    End Sub

    Public Sub ShowFor(res As CliRunResult)
        Dim card = res?.Checkup
        If res IsNot _shown Then
            _saveAnswer.Text = ""
            _remove.ShowFor("")
        End If
        _shown = res
        Visibility = If(card IsNot Nothing, Visibility.Visible, Visibility.Collapsed)
        If card Is Nothing Then Return

        Dim orNone = Function(s As String) If(String.IsNullOrWhiteSpace(s), Localization.T("shell_checkup_not_reported"), s)
        Dim health = card.HealthSummary
        If health = "" OrElse health = "not reported by this bridge" Then health = Localization.T("shell_checkup_health_none")
        If health = "no problem reported" Then health = Localization.T("shell_checkup_health_ok")

        _lines.Children.Clear()
        AddLine("shell_checkup_model_fmt", orNone(card.Model))
        AddLine("shell_checkup_serial_fmt", orNone(card.SerialNumber))
        AddLine("shell_checkup_advertised_fmt", Gb(card.AdvertisedBytes))
        AddLine("shell_checkup_verified_fmt", Gb(card.VerifiedBytes))
        AddLine("shell_checkup_write_fmt", card.WriteMBps.ToString("0.0", CultureInfo.CurrentCulture))
        AddLine("shell_checkup_read_fmt", card.ReadMBps.ToString("0.0", CultureInfo.CurrentCulture))
        AddLine("shell_checkup_health_fmt", health)

        _save.Content = Localization.T("shell_checkup_save")

        Dim left = If(res.ResultInfo?.FilesLeft Is Nothing, 0, res.ResultInfo.FilesLeft.Count)
        _remove.ShowFor(If(card.MayOfferRemoval(left), card.DriveLetter, ""))
    End Sub

    Private Sub AddLine(key As String, value As String)
        _lines.Children.Add(WpfControlKit.MakeLabel(Localization.Format(Localization.T(key), value), "TextPrimary"))
    End Sub

    ' Binary gigabytes, as the command and its report count them.
    Private Shared Function Gb(bytes As Double) As String
        Return (bytes / (1024.0 * 1024.0 * 1024.0)).ToString("0.00", CultureInfo.CurrentCulture)
    End Function

    Private Sub SaveReport()
        Dim card = _shown?.Checkup
        If card Is Nothing Then Return
        Dim dlg As New Microsoft.Win32.SaveFileDialog() With {
            .Filter = Localization.T("shell_checkup_filter_txt") & " (*.txt)|*.txt|" &
                      Localization.T("shell_checkup_filter_html") & " (*.html)|*.html",
            .FileName = "drive-checkup-" & DateTime.Now.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture),
            .AddExtension = True,
            .OverwritePrompt = True
        }
        If Not dlg.ShowDialog(Window.GetWindow(_saveAnswer)).GetValueOrDefault() Then Return
        Try
            Dim html = dlg.FileName.EndsWith(".html", StringComparison.OrdinalIgnoreCase)
            File.WriteAllText(dlg.FileName, If(html, card.ReportHtml, card.ReportText), New UTF8Encoding(False))
            _saveAnswer.Text = Localization.Format(Localization.T("shell_checkup_saved_fmt"), dlg.FileName)
        Catch ex As Exception
            ShellLog.Write("save the checkup report", ex)
            _saveAnswer.Text = Localization.Format(Localization.T("shell_checkup_save_failed_fmt"), Problems.Cause(ex))
        End Try
    End Sub
End Class
