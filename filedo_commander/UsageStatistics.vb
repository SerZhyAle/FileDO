Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.Json
Imports System.Text.RegularExpressions
Imports System.Threading

' FILEDO-1320: what Commander is used for. Counts only - action ids, kinds, numbers, dates and versions,
' never a file name, folder, path, address, command text or user name. A file of this computer and this
' user, never exported with the settings. No WPF types: the file compiles alone (its rows run in seconds).

Public Enum StatisticsMode
    Off
    Basic
    Full
End Enum

' One local day; also the delta a caller hands to Add.
Public NotInheritable Class UsageDay
    Public Property Starts As Long
    Public Property ActiveSeconds As Double
    Public Property Items As Long
    Public Property Runs As New Dictionary(Of String, Long)()        ' "copy.done": runs by operation and result
    Public Property Actions As New Dictionary(Of String, Long)()     ' full: action id
    Public Property RunSeconds As New Dictionary(Of String, Double)() ' full: operation
    Public Property Launches As New Dictionary(Of String, Long)()    ' full: LaunchKind name

    Public ReadOnly Property IsEmpty As Boolean
        Get
            Return Starts = 0 AndAlso ActiveSeconds <= 0 AndAlso Items = 0 AndAlso Runs.Count = 0 AndAlso
                Actions.Count = 0 AndAlso RunSeconds.Count = 0 AndAlso Launches.Count = 0
        End Get
    End Property

    Friend Sub Merge(other As UsageDay)
        Starts += other.Starts
        ActiveSeconds += other.ActiveSeconds
        Items += other.Items
        Sum(Runs, other.Runs)
        Sum(Actions, other.Actions)
        Sum(Launches, other.Launches)
        For Each pair In other.RunSeconds
            Dim had As Double = 0
            RunSeconds.TryGetValue(pair.Key, had)
            RunSeconds(pair.Key) = had + pair.Value
        Next
    End Sub

    Private Shared Sub Sum(into As Dictionary(Of String, Long), from As Dictionary(Of String, Long))
        For Each pair In from
            Dim had As Long = 0
            into.TryGetValue(pair.Key, had)
            into(pair.Key) = had + pair.Value
        Next
    End Sub
End Class

' The file, and what Snapshot answers.
Public NotInheritable Class UsageData
    Public Const Format As Integer = 1

    Public Property Version As Integer = Format
    ' The baseline, kept through a trim and a reset.
    Public Property FirstStart As String = ""
    Public Property FirstVersion As String = ""
    Public Property CountingSince As String = ""
    ' Days before this one were removed: another window's unwritten counts do not bring them back.
    Public Property TrimmedBefore As String = ""
    Public Property Days As New SortedDictionary(Of String, UsageDay)(StringComparer.Ordinal)

    Public Function Totals() As UsageDay
        Dim all As New UsageDay()
        For Each one In Days.Values
            all.Merge(one)
        Next
        Return all
    End Function
End Class

Public NotInheritable Class UsageStatistics
    Public Const ModeSetting As String = "statistics.mode"

    Private ReadOnly _file As String
    Private ReadOnly _mode As Func(Of String)
    Private ReadOnly _version As String
    Private ReadOnly _today As Func(Of DateTime)
    Private ReadOnly _mutexName As String
    Private ReadOnly _pendingLock As New Object()
    Private ReadOnly _diskLock As New Object()
    Private _pending As New Dictionary(Of String, UsageDay)(StringComparer.Ordinal)

    ' mode: the stored word, read at each Add. today: the local clock (a row sets its own).
    Public Sub New(file As String, mode As Func(Of String), version As String, Optional today As Func(Of DateTime) = Nothing)
        _file = Path.GetFullPath(file)
        _mode = mode
        _version = If(version IsNot Nothing AndAlso Regex.IsMatch(version, "^[0-9A-Za-z.\-]{1,40}$"), version, "")
        _today = If(today, Function() DateTime.Now)
        _mutexName = "Local\FileDOCommander.statistics." & Key(_file)
    End Sub

    Public ReadOnly Property FilePath As String
        Get
            Return _file
        End Get
    End Property

    Public Shared Function ModeOf(word As String) As StatisticsMode
        Select Case word
            Case "off" : Return StatisticsMode.Off
            Case "basic" : Return StatisticsMode.Basic
            Case Else : Return StatisticsMode.Full
        End Select
    End Function

    ' By the rule of LaunchHistory.FileFor: one file per settings folder under this user's local data; a
    ' settings folder inside TEMP (the self-test's) keeps it beside itself.
    Public Shared Function FileFor(settingsFolder As String) As String
        Dim full = Path.GetFullPath(settingsFolder).TrimEnd("\"c)
        If full.StartsWith(Path.GetTempPath(), StringComparison.OrdinalIgnoreCase) Then Return Path.Combine(full, "statistics.local")
        Return Path.Combine(CommanderAppData.CommanderRoot(), "statistics-" & Key(full) & ".json")
    End Function

    Private Shared Function Key(text As String) As String
        Return Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(text.ToUpperInvariant()))).Substring(0, 16)
    End Function

    ' An id made from the user's own words counts as its kind: a user command, a bar button's key and a
    ' scenario are never named. Anything that is not shaped like an action id is "other".
    Public Shared Function ActionKind(id As String) As String
        If id Is Nothing Then Return "other"
        If id.StartsWith("user.", StringComparison.OrdinalIgnoreCase) Then Return "user"
        If id.StartsWith("button.key.", StringComparison.OrdinalIgnoreCase) Then Return "button"
        If id.StartsWith("prog.scenario.", StringComparison.OrdinalIgnoreCase) Then Return "prog.scenario"
        Return If(id.Length <= 64 AndAlso Regex.IsMatch(id, "^[A-Za-z][A-Za-z0-9]*(\.[A-Za-z0-9]+)*\z"), id, "other")
    End Function

    Public Shared Function OperationKind(runKind As String) As String
        Select Case runKind
            Case "Copy" : Return "copy"
            Case "Move" : Return "move"
            Case "Delete", "DeleteNow" : Return "delete"
            Case Else : Return "other"
        End Select
    End Function

    ' ---- the deltas ---------------------------------------------------------------------------------

    Public Shared Function Start() As UsageDay
        Return New UsageDay() With {.Starts = 1}
    End Function

    Public Shared Function Active(seconds As Double) As UsageDay
        Return New UsageDay() With {.ActiveSeconds = Math.Max(0, seconds)}
    End Function

    Public Shared Function Action(id As String) As UsageDay
        Dim delta As New UsageDay()
        delta.Actions(ActionKind(id)) = 1
        Return delta
    End Function

    Public Shared Function Launch(launchKind As String) As UsageDay
        Dim delta As New UsageDay()
        delta.Launches(ActionKind(launchKind)) = 1
        Return delta
    End Function

    ' The end of one run: runKind is the RunKind name, state the record's "done", "stopped" or "failed".
    ' Items count as handled for a run that ended well.
    Public Shared Function Run(runKind As String, state As String, items As Long, seconds As Double) As UsageDay
        Dim operation = OperationKind(runKind)
        Dim result = If(state = "done" OrElse state = "stopped", state, "failed")
        Dim delta As New UsageDay() With {.Items = If(result = "done", Math.Max(0L, items), 0L)}
        delta.Runs(operation & "." & result) = 1
        If seconds > 0 Then delta.RunSeconds(operation) = seconds
        Return delta
    End Function

    ' ---- the public operations ----------------------------------------------------------------------

    ' Keeps the delta in memory under today; Flush writes it. Off keeps nothing, basic no detail.
    Public Sub Add(delta As UsageDay)
        Dim mode = ModeOf(_mode())
        If mode = StatisticsMode.Off OrElse delta Is Nothing Then Return
        Dim kept As New UsageDay()
        kept.Merge(delta)
        If mode = StatisticsMode.Basic Then
            kept.Actions.Clear()
            kept.RunSeconds.Clear()
            kept.Launches.Clear()
        End If
        If kept.IsEmpty Then Return
        Dim day = DayWord(_today())
        SyncLock _pendingLock
            MergeDay(_pending, day, kept)
        End SyncLock
    End Sub

    ' The baseline and the days, with what this window has not written yet.
    Public Function Snapshot() As UsageData
        SyncLock _diskLock
            Dim data As UsageData = Nothing
            Locked(Sub() data = Read())
            If data Is Nothing Then data = New UsageData()
            SyncLock _pendingLock
                Apply(data, _pending)
            End SyncLock
            Return data
        End SyncLock
    End Function

    ' Adds this window's own counts to the file. False: not written now, kept for the next time.
    Public Function Flush() As Boolean
        Return Change(Nothing, False)
    End Function

    ' Removes every day before the date and keeps that day.
    Public Function TrimBefore([date] As DateTime) As Boolean
        Dim first = DayWord([date])
        Return Change(Sub(data)
                          For Each old In data.Days.Keys.Where(Function(d) String.CompareOrdinal(d, first) < 0).ToList()
                              data.Days.Remove(old)
                          Next
                          If String.CompareOrdinal(first, data.TrimmedBefore) > 0 Then data.TrimmedBefore = first
                          If String.CompareOrdinal(first, data.CountingSince) > 0 Then data.CountingSince = first
                      End Sub, True)
    End Function

    ' Removes every count; the first start and first version stay, counting starts today.
    Public Function Reset() As Boolean
        Dim today = DayWord(_today())
        Return Change(Sub(data)
                          data.Days.Clear()
                          data.CountingSince = today
                          data.TrimmedBefore = today
                      End Sub, True)
    End Function

    ' ---- the file -----------------------------------------------------------------------------------

    Private Function Change(edit As Action(Of UsageData), always As Boolean) As Boolean
        SyncLock _diskLock
            Dim mine As Dictionary(Of String, UsageDay)
            SyncLock _pendingLock
                mine = _pending
                _pending = New Dictionary(Of String, UsageDay)(StringComparer.Ordinal)
            End SyncLock
            If mine.Count = 0 AndAlso Not always Then Return True
            Dim written = False
            Try
                Locked(Sub()
                           Dim data = Read()
                           If data Is Nothing Then Return
                           ' Nothing to trim or reset where nothing was ever counted.
                           If mine.Count = 0 AndAlso Not File.Exists(_file) Then
                               written = True
                               Return
                           End If
                           Apply(data, mine)
                           edit?.Invoke(data)
                           Write(data)
                           written = True
                       End Sub)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
            If Not written Then
                SyncLock _pendingLock
                    For Each pair In mine
                        MergeDay(_pending, pair.Key, pair.Value)
                    Next
                End SyncLock
            End If
            Return written
        End SyncLock
    End Function

    ' Two Commander processes add their own deltas one at a time.
    Private Sub Locked(work As Action)
        Using gate As New Mutex(False, _mutexName)
            Try
                If Not gate.WaitOne(TimeSpan.FromSeconds(5)) Then Return
            Catch ex As AbandonedMutexException
                ' The other process ended while holding it; the file is whole (written by a move).
            End Try
            Try
                work()
            Finally
                gate.ReleaseMutex()
            End Try
        End Using
    End Sub

    ' A broken file reads as empty. Nothing: it cannot be read now, or a newer Commander wrote it - in
    ' both cases it is left as it is.
    Private Function Read() As UsageData
        Try
            If Not File.Exists(_file) Then Return New UsageData()
            Dim data = JsonSerializer.Deserialize(Of UsageData)(File.ReadAllBytes(_file))
            If data Is Nothing OrElse data.Days Is Nothing Then Return New UsageData()
            If data.Version > UsageData.Format Then Return Nothing
            Dim clean As New UsageData() With {
                .FirstStart = If(data.FirstStart, ""), .FirstVersion = If(data.FirstVersion, ""),
                .CountingSince = If(data.CountingSince, ""), .TrimmedBefore = If(data.TrimmedBefore, "")}
            For Each pair In data.Days
                Dim day = pair.Value
                If day Is Nothing OrElse day.Runs Is Nothing OrElse day.Actions Is Nothing OrElse
                   day.RunSeconds Is Nothing OrElse day.Launches Is Nothing Then Continue For
                clean.Days(pair.Key) = day
            Next
            Return clean
        Catch ex As JsonException
            Return New UsageData()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return Nothing
        End Try
    End Function

    Private Sub Apply(data As UsageData, deltas As Dictionary(Of String, UsageDay))
        For Each pair In deltas
            If String.CompareOrdinal(pair.Key, data.TrimmedBefore) < 0 Then Continue For
            Dim day As UsageDay = Nothing
            If Not data.Days.TryGetValue(pair.Key, day) Then
                day = New UsageDay()
                data.Days(pair.Key) = day
            End If
            day.Merge(pair.Value)
            If data.FirstStart.Length = 0 Then
                data.FirstStart = pair.Key
                data.FirstVersion = _version
            End If
            If data.CountingSince.Length = 0 Then data.CountingSince = pair.Key
        Next
    End Sub

    Private Sub Write(data As UsageData)
        Directory.CreateDirectory(Path.GetDirectoryName(_file))
        Dim temp = _file & "." & Guid.NewGuid().ToString("N") & ".tmp"
        Try
            Using stream As New FileStream(temp, FileMode.CreateNew, FileAccess.Write, FileShare.None)
                Dim bytes = JsonSerializer.SerializeToUtf8Bytes(data)
                stream.Write(bytes, 0, bytes.Length)
                stream.Flush(True)
            End Using
            File.Move(temp, _file, True)
        Finally
            If File.Exists(temp) Then File.Delete(temp)
        End Try
    End Sub

    Private Shared Sub MergeDay(into As Dictionary(Of String, UsageDay), day As String, delta As UsageDay)
        Dim had As UsageDay = Nothing
        If Not into.TryGetValue(day, had) Then
            had = New UsageDay()
            into(day) = had
        End If
        had.Merge(delta)
    End Sub

    Private Shared Function DayWord([date] As DateTime) As String
        Return [date].ToString("yyyy-MM-dd", CultureInfo.InvariantCulture)
    End Function
End Class
