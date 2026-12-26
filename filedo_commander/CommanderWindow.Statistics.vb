Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Threading.Tasks
Imports System.Windows.Threading

' FILEDO-1320: where the usage statistics (UsageStatistics.vb) are counted from.
Partial Public NotInheritable Class CommanderWindow

    Private _statistics As UsageStatistics
    Private _statisticsTimer As DispatcherTimer
    Private ReadOnly _activeClock As New Stopwatch()   ' monotonic: a changed system time counts nothing
    Private ReadOnly _countedRuns As New HashSet(Of String)(StringComparer.Ordinal)

    ' One file per settings folder; a settings folder moved while running takes a new one.
    Friend ReadOnly Property Statistics As UsageStatistics
        Get
            Dim file = IO.Path.GetFullPath(UsageStatistics.FileFor(_store.Folder))
            If _statistics Is Nothing OrElse Not String.Equals(_statistics.FilePath, file, StringComparison.OrdinalIgnoreCase) Then
                _statistics?.Flush()
                _statistics = New UsageStatistics(file, Function() _store.PcPart.GetString(UsageStatistics.ModeSetting),
                                                  SettingsPageAbout.BuildStamp())
            End If
            Return _statistics
        End Get
    End Property

    ' The end of a run or a job: the one hook of both, each run once.
    Private Sub RunEnded(record As RunRecord)
        If Not _countedRuns.Add(record.Id) Then Return
        LogRunEnd(record)
        Dim seconds = If(record.Finished.HasValue, (record.Finished.Value - record.Started).TotalSeconds, 0)
        Statistics.Add(UsageStatistics.Run(record.Kind.ToString(), record.State, record.Items, seconds))
    End Sub

    ' A start of Commander, then the time one of its windows is in front.
    Private Sub StartStatistics()
        If _statisticsTimer IsNot Nothing Then Return
        Statistics.Add(UsageStatistics.Start())
        _statisticsTimer = New DispatcherTimer(DispatcherPriority.Background, Dispatcher) With {.Interval = TimeSpan.FromSeconds(30)}
        AddHandler _statisticsTimer.Tick, Sub()
                                              CountActiveTime()
                                              Dim store = Statistics
                                              Task.Run(Function() store.Flush())
                                              CleanLogOnNewDay()
                                          End Sub
        _statisticsTimer.Start()
        Dim app = Application.Current
        If app Is Nothing Then Return
        AddHandler app.Activated, AddressOf OnAppActivated
        AddHandler app.Deactivated, AddressOf OnAppDeactivated
        AddHandler Closed, Sub()
                               _statisticsTimer.Stop()
                               RemoveHandler app.Activated, AddressOf OnAppActivated
                               RemoveHandler app.Deactivated, AddressOf OnAppDeactivated
                           End Sub
        If IsActive Then _activeClock.Start()
    End Sub

    Private Sub OnAppActivated(sender As Object, e As EventArgs)
        _activeClock.Start()
    End Sub

    Private Sub OnAppDeactivated(sender As Object, e As EventArgs)
        CountActiveTime()
        _activeClock.Reset()
    End Sub

    Private Sub CountActiveTime()
        If _activeClock.Elapsed <= TimeSpan.Zero Then Return
        Statistics.Add(UsageStatistics.Active(_activeClock.Elapsed.TotalSeconds))
        If _activeClock.IsRunning Then _activeClock.Restart() Else _activeClock.Reset()
    End Sub

    ' What is not written yet, when the window closes.
    Private Sub SaveStatistics()
        CountActiveTime()
        Statistics.Flush()
    End Sub
End Class
