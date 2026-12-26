Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports System.Windows.Controls
Imports System.Windows.Threading
Imports Sza.UiKit.Lists
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' WPF system tray icon, dynamic KitMenus menu, 1 s status tooltip / 5 s snapshot refresh,
' and completion balloon notifications built on Sza.UiKit.Shell.KitTrayIcon (zero WinForms).
Public NotInheritable Class TrayIcon
    Implements IDisposable

    Public Shared BalloonSinkForTest As Action(Of String, String, Tone) = Nothing

    Private ReadOnly _host As AppHost
    Private ReadOnly _tray As KitTrayIcon
    Private ReadOnly _timer As DispatcherTimer
    Private _ticks As Integer
    Private _visibleShadow As Boolean
    Private _lastToolTip As String = "FileDO"
    Private _disposed As Boolean

    ' `hostJobs` counts the job host's running and waiting jobs: with any, "Stop at a safe point and exit" stands
    ' before Exit (FILEDO-0422).
    Public Shared Function MenuKeys(packaged As Boolean, mounted As Integer, jobs As Integer, Optional hostJobs As Integer = 0) As String()
        Dim keys As New List(Of String) From {"app.show", "disks.manager", "-"}
        If Not packaged AndAlso mounted > 0 Then keys.Add("disks.unmount-all")
        If jobs > 0 Then keys.Add("jobs.stop-all")
        If keys.Last() <> "-" Then keys.Add("-")
        keys.Add("settings.startup")
        keys.Add("help.index")
        If hostJobs > 0 Then keys.Add("jobs.safe-exit")
        keys.Add("app.exit")
        Return keys.ToArray()
    End Function

    Public Shared Function ShouldShow(hiddenStart As Boolean, hiddenWindows As Integer) As Boolean
        Return hiddenStart OrElse hiddenWindows > 0
    End Function

    Public Shared Function FormatStatusTooltip(runningJobs As Integer, mountedDisks As Integer) As String
        Dim text = Localization.Format(Localization.T("tray_status"), runningJobs, mountedDisks)
        Return If(text.Length > 63, text.Substring(0, 63), text)
    End Function

    Public Sub New(owner As AppHost, Optional enableNativeIcon As Boolean = True)
        _host = owner
        _tray = New KitTrayIcon() With {
            .ToolTip = "FileDO",
            .DefaultCommandId = "app.show",
            .Commands = AddressOf BuildMenuCommands
        }
        If enableNativeIcon Then
            Try
                Using s = AppIcons.OpenTrayIconStream()
                    If s IsNot Nothing Then _tray.SetIcon(s)
                End Using
            Catch ex As Exception
                ShellLog.Write("set tray icon", ex)
            End Try
        End If
        AddHandler _tray.Click, Sub(sender, e) _host.ShowShell()
        AddHandler _tray.BalloonClick, Sub() OpenLastNotice()
        _timer = New DispatcherTimer(TimeSpan.FromSeconds(1), DispatcherPriority.Background,
                                     Sub() UpdateState(), Dispatcher.CurrentDispatcher)
        _timer.Start()
    End Sub

    Public ReadOnly Property Visible As Boolean
        Get
            Return _visibleShadow OrElse _tray.Visible
        End Get
    End Property

    Public ReadOnly Property ToolTipText As String
        Get
            Return _lastToolTip
        End Get
    End Property

    Public Sub UpdateState()
        If _disposed Then Return
        Dim shouldBeVisible = _host.TrayHeld OrElse _host.HostHoldsJobs
        _visibleShadow = shouldBeVisible
        Try
            _tray.Visible = shouldBeVisible
        Catch ex As Exception
            ShellLog.Write("update tray visibility", ex)
        End Try
        _ticks += 1
        If shouldBeVisible AndAlso _ticks Mod 5 = 0 Then _host.RefreshTraySnapshot()
        Dim text = FormatStatusTooltip(_host.RunningJobs, _host.MountedDisks)
        _lastToolTip = text
        Try
            _tray.ToolTip = text
        Catch ex As Exception
            ShellLog.Write("update tray tooltip", ex)
        End Try
    End Sub

    Public Function BuildMenuCommands() As IReadOnlyList(Of KitCommand)
        Dim result As New List(Of KitCommand)()
        Dim startGroupNext = False
        For Each key In MenuKeys(PackagingInfo.IsPackaged(), _host.MountedDisks, _host.RunningJobs, _host.Jobs.RunningCount + _host.Jobs.WaitingCount)
            If key = "-" Then
                startGroupNext = True
                Continue For
            End If
            Dim entryCmd = ShellCommands.FindId(key)
            If entryCmd Is Nothing Then Continue For
            Dim which = entryCmd.Command
            Dim cmd As New KitCommand(entryCmd.Id, Localization.T(entryCmd.LabelKey),
                                      Function(ctx)
                                          ShellCommands.Run(which, Nothing)
                                          Return Task.CompletedTask
                                      End Function) With {
                .StartsGroup = startGroupNext
            }
            If which = ShellCommandId.StartupSettings Then
                cmd.Checked = Function() Not PackagingInfo.IsPackaged() AndAlso
                                         Not String.Equals(ShellSettings.Autostart(), "off", StringComparison.OrdinalIgnoreCase)
            End If
            result.Add(cmd)
            startGroupNext = False
        Next
        Return result
    End Function

    Public Function BuildContextMenu() As ContextMenu
        Return KitMenus.Create(BuildMenuCommands(),
                               Function() New CommandContext(Array.Empty(Of String)(), Array.Empty(Of Object)(), Nothing),
                               "app.show")
    End Function

    Public Sub Finished()
        UpdateState()
        If Visible AndAlso ShellSettings.FinishNotification() Then
            Dim title = "FileDO"
            Dim text = Localization.T("tray_finished")
            BalloonSinkForTest?.Invoke(title, text, Tone.Info)
            Try
                _tray.ShowBalloon(title, text, Tone.Info)
            Catch ex As Exception
                ShellLog.Write("show tray balloon", ex)
            End Try
        End If
    End Sub

    ' The end notice of a job of the host (FILEDO-0416): for background and queued jobs, with the result - done, done
    ' with problems or stopped - and a click that opens the job's details. The Settings switch "Notify when a job
    ' finishes" still decides; a job started with Start is watched by whoever started it and gets no notice.
    Public Shared Function NoticeFor(job As HostJob) As String
        If job Is Nothing OrElse job.Place = JobHost.PlaceNow OrElse Not ShellSettings.FinishNotification() Then Return Nothing
        Return JobHost.NoticeText(job)
    End Function

    Public Shared SoundSinkForTest As Action(Of String) = Nothing

    ' The sound of a background or queued job's end (FILEDO-0422, Commander's Settings > When Commander closes):
    ' off until turned on; "done" or "problems", Nothing when no sound is due.
    Public Shared Function SoundFor(job As HostJob) As String
        If job Is Nothing OrElse job.Place = JobHost.PlaceNow OrElse Not SharedPrefs.FinishSound() Then Return Nothing
        Return If(job.ResultWord = "done", "done", "problems")
    End Function

    Public Sub JobFinished(job As HostJob)
        UpdateState()
        Dim sound = SoundFor(job)
        If sound IsNot Nothing Then
            If SoundSinkForTest IsNot Nothing Then
                SoundSinkForTest(sound)
            Else
                Try
                    If sound = "done" Then Global.System.Media.SystemSounds.Asterisk.Play() Else Global.System.Media.SystemSounds.Exclamation.Play()
                Catch ex As Exception
                    ShellLog.Write("play a job's end sound", ex)
                End Try
            End If
        End If
        Dim text = NoticeFor(job)
        If text Is Nothing Then Return
        _lastNoticeReport = job.ReportPath
        Dim tone = If(job.ResultWord = "done", Sza.UiKit.Model.Tone.Info, Sza.UiKit.Model.Tone.Warning)
        BalloonSinkForTest?.Invoke("FileDO", text, tone)
        If Not Visible Then Return
        Try
            _tray.ShowBalloon("FileDO", text, tone)
        Catch ex As Exception
            ShellLog.Write("show a job's end notice", ex)
        End Try
    End Sub

    Private _lastNoticeReport As String = ""

    Private Sub OpenLastNotice()
        If String.IsNullOrEmpty(_lastNoticeReport) OrElse Not IO.File.Exists(_lastNoticeReport) Then
            _host.ShowShell()
            Return
        End If
        WpfUiHelpers.OpenTextFile(IntPtr.Zero, _lastNoticeReport)
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        _visibleShadow = False
        _timer.Stop()
        Try
            _tray.Visible = False
            _tray.Dispose()
        Catch ex As Exception
            ShellLog.Write("dispose tray icon", ex)
        End Try
    End Sub

End Class
