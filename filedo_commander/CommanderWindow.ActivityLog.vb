Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks

' FILEDO-1321: what Commander writes into its activity log (ActivityLog.vb).
Partial Public NotInheritable Class CommanderWindow

    Private _activityLog As ActivityLog
    Private _logCleanedDay As Date
    Private _logClosed As Boolean

    Friend ReadOnly Property Log As ActivityLog
        Get
            Dim folder = ActivityLog.FolderFor(_store.Folder)
            If _activityLog Is Nothing OrElse Not String.Equals(_activityLog.Folder, IO.Path.GetFullPath(folder).TrimEnd("\"c), StringComparison.OrdinalIgnoreCase) Then
                _activityLog?.Flush()
                _activityLog = New ActivityLog(folder, Function() _store.PcPart.GetString(ActivityLog.ModeSetting))
            End If
            Return _activityLog
        End Get
    End Property

    ' At start and when the day changes; off the window's thread.
    Private Sub CleanLogOnNewDay()
        If _logCleanedDay = Date.Today Then Return
        _logCleanedDay = Date.Today
        Dim keep = ActivityLog.KeepDaysOf(_store.PcPart.GetNumber(ActivityLog.KeepDaysSetting, 0))
        If keep = 0 Then Return
        Dim target = Log
        Task.Run(Function() target.AutoClean(keep))
    End Sub

    Private Sub StartLog()
        CleanLogOnNewDay()
        Log.Add(New ActivityEvent() With {.Name = "start"})
    End Sub

    Private Sub CloseLog()
        If _statisticsTimer Is Nothing Then Return   ' never started
        If Not _logClosed Then
            _logClosed = True
            Log.Add(New ActivityEvent() With {.Name = "close"})
        End If
        Log.Flush()
    End Sub

    ' name: "action", "refused" or "failed".
    Private Sub LogAction(name As String, id As String, c As ActionContext, Optional errorText As String = "")
        Dim entry As New ActivityEvent() With {.Name = name, .ActionId = id, .ErrorText = errorText}
        If ActivityLog.ModeOf(_store.PcPart.GetString(ActivityLog.ModeSetting)) = LogMode.Full Then
            entry.Folder = c.Folder
            entry.Names = c.Paths
        End If
        If c.Paths IsNot Nothing Then entry.Items = c.Paths.Count()
        Log.Add(entry)
    End Sub

    ' An exception filter: the failure is written and goes on as it was.
    Private Function LogFailure(id As String, c As ActionContext, ex As Exception) As Boolean
        LogAction("failed", id, c, ex.Message)
        Return False
    End Function

    Private Function LogRefused(id As String, c As ActionContext) As Boolean
        LogAction("refused", id, c)
        Return True
    End Function

    Private Sub LogLaunch(kind As LaunchKind, command As String, program As String, folder As String, names As IEnumerable(Of String))
        Log.Add(New ActivityEvent() With {.Name = "launch", .Operation = kind.ToString(), .Command = command,
                                          .Program = program, .Folder = folder, .Names = names})
    End Sub

    Private Sub LogRunStart(record As RunRecord, sources As IEnumerable(Of String))
        Dim entry As New ActivityEvent() With {.Name = "run-start", .Operation = UsageStatistics.OperationKind(record.Kind.ToString()),
                                               .Folder = record.Destination, .Names = sources}
        If sources IsNot Nothing Then entry.Items = sources.Count()
        Log.Add(entry)
    End Sub

    Private Sub LogRunEnd(record As RunRecord)
        Log.Add(New ActivityEvent() With {
            .Name = "run-end", .Operation = UsageStatistics.OperationKind(record.Kind.ToString()), .Items = record.Items,
            .Result = record.State, .Seconds = If(record.Finished.HasValue, CType((record.Finished.Value - record.Started).TotalSeconds, Double?), Nothing),
            .Folder = record.Destination, .Names = {record.FirstItem},
            .ErrorText = If(record.State = "done", "", record.Message)})
    End Sub

    ' A run or job that did not start.
    Private Sub LogNotStarted(name As String, operation As String, Optional errorText As String = "")
        Log.Add(New ActivityEvent() With {.Name = name, .Operation = operation, .ErrorText = errorText})
    End Sub
End Class
