Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Security.Cryptography
Imports System.Text
Imports System.Text.RegularExpressions
Imports System.Threading

' FILEDO-1321: Commander's activity log - plain UTF-8 text, one line per event, one file per local day.
' Off by default. "basic" holds no file name, folder, path, command or address; "full" adds them. A
' password is written in neither. No WPF types: the file compiles alone with CommanderAppData.vb, UsageStatistics.vb and
' BarSecrets (tests/check-commander-activity-log.ps1).

Public Enum LogMode
    Off
    Basic
    Full
End Enum

' One event as the caller knows it; the mode decides what of it is written.
Public NotInheritable Class ActivityEvent
    Public Property Name As String = ""                 ' start, close, action, launch, run-start, run-end, refused, failed
    ' Written in both modes: controlled words and numbers only.
    Public Property ActionId As String = ""
    Public Property Operation As String = ""
    Public Property Items As Long?
    Public Property Result As String = ""
    Public Property Seconds As Double?
    ' Full only.
    Public Property Folder As String = ""
    Public Property Names As IEnumerable(Of String)
    Public Property Command As String = ""
    Public Property Program As String = ""              ' what Command is for, for the password check
    Public Property ErrorText As String = ""
End Class

Public NotInheritable Class ActivityLog
    Public Const ModeSetting As String = "log.mode"
    Public Const KeepDaysSetting As String = "log.keepDays"   ' 0 or absent: nothing is cleaned
    Public Const SuggestedKeepDays As Integer = 30
    Public Const MaxKeepDays As Integer = 3650
    Public Const DayLimit As Long = 32L * 1024 * 1024
    Public Const ErrorsFileName As String = "filedo_commander_errors.log"
    Public Const ClosingLine As String = "log closed for this day: the size limit is reached"
    Public Const PasswordMarker As String = "<left out: password>"
    Public Const NamesKept As Integer = 20
    Private Const TextKept As Integer = 2000
    Private Const QueueKept As Integer = 5000

    Private ReadOnly _folder As String
    Private ReadOnly _mode As Func(Of String)
    Private ReadOnly _now As Func(Of DateTime)
    Private ReadOnly _limit As Long
    Private ReadOnly _mutexName As String
    Private ReadOnly _queueLock As New Object()
    Private ReadOnly _diskLock As New Object()
    Private ReadOnly _queue As New Queue(Of KeyValuePair(Of String, String))()   ' day, line
    Private _writing As Boolean

    ' mode: the stored word, read at each Add. now and limit: a row sets its own.
    Public Sub New(folder As String, mode As Func(Of String), Optional now As Func(Of DateTime) = Nothing, Optional limit As Long = DayLimit)
        _folder = Path.GetFullPath(folder).TrimEnd("\"c)
        _mode = mode
        _now = If(now, Function() DateTime.Now)
        _limit = limit
        _mutexName = "Local\FileDOCommander.log." &
            Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(_folder.ToUpperInvariant()))).Substring(0, 16)
    End Sub

    Public ReadOnly Property Folder As String
        Get
            Return _folder
        End Get
    End Property

    ' Anything but the two known words is off.
    Public Shared Function ModeOf(word As String) As LogMode
        Select Case word
            Case "basic" : Return LogMode.Basic
            Case "full" : Return LogMode.Full
            Case Else : Return LogMode.Off
        End Select
    End Function

    Public Shared Function KeepDaysOf(stored As Double) As Integer
        If Not (stored >= 1) Then Return 0
        Return CInt(Math.Min(MaxKeepDays, Math.Floor(stored)))
    End Function

    ' "logs" under this user's local data; a settings folder inside TEMP (the self-test's) keeps it
    ' beside itself.
    Public Shared Function FolderFor(settingsFolder As String) As String
        Dim full = Path.GetFullPath(settingsFolder).TrimEnd("\"c)
        If full.StartsWith(Path.GetTempPath(), StringComparison.OrdinalIgnoreCase) Then Return Path.Combine(full, "logs")
        Return Path.Combine(CommanderAppData.CommanderRoot(), "logs")
    End Function

    ' The crash record lies beside the logs folder and is written whatever the mode.
    Private ReadOnly Property ErrorsFile As String
        Get
            Return Path.Combine(Path.GetDirectoryName(_folder), ErrorsFileName)
        End Get
    End Property

    Public ReadOnly Property HasCrashRecord As Boolean
        Get
            Return File.Exists(ErrorsFile)
        End Get
    End Property

    ' ---- writing ------------------------------------------------------------------------------------

    ' Queues one line; a background task writes it. Never throws.
    Public Sub Add(entry As ActivityEvent)
        Try
            Dim mode = ModeOf(_mode())
            If mode = LogMode.Off OrElse entry Is Nothing Then Return
            Dim time = _now()
            Dim line = Format(entry, mode, time)
            SyncLock _queueLock
                If _queue.Count >= QueueKept Then Return
                _queue.Enqueue(New KeyValuePair(Of String, String)(DayWord(time), line))
                If _writing Then Return
                _writing = True
            End SyncLock
            Task.Run(Sub() Drain())
        Catch
            ' A log never disturbs the program.
        End Try
    End Sub

    ' Writes what is queued, on the calling thread (closing, and before the operations below).
    Public Sub Flush()
        SyncLock _diskLock
            WriteQueued()
        End SyncLock
    End Sub

    Private Sub Drain()
        Do
            SyncLock _diskLock
                WriteQueued()
            End SyncLock
            SyncLock _queueLock
                If _queue.Count = 0 Then
                    _writing = False
                    Return
                End If
            End SyncLock
        Loop
    End Sub

    Private Sub WriteQueued()
        Dim batch As List(Of KeyValuePair(Of String, String))
        SyncLock _queueLock
            batch = _queue.ToList()
            _queue.Clear()
        End SyncLock
        If batch.Count = 0 Then Return
        Try
            Locked(Sub()
                       Directory.CreateDirectory(_folder)
                       For Each dayLines In batch.GroupBy(Function(p) p.Key)
                           Append(Path.Combine(_folder, "activity-" & dayLines.Key & ".log"), dayLines.Select(Function(p) p.Value))
                       Next
                   End Sub)
        Catch
            ' What cannot be written is lost.
        End Try
    End Sub

    Private Sub Append(file As String, lines As IEnumerable(Of String))
        Dim utf8 As New UTF8Encoding(False)
        Using stream As New FileStream(file, FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.ReadWrite Or FileShare.Delete)
            For Each line In lines
                Dim bytes = utf8.GetBytes(line & Environment.NewLine)
                If stream.Length + bytes.Length > _limit Then
                    Dim closing = utf8.GetBytes(ClosingLine & Environment.NewLine)
                    If Not EndsWith(stream, closing) Then
                        stream.Seek(0, SeekOrigin.End)
                        stream.Write(closing, 0, closing.Length)
                    End If
                    Return
                End If
                stream.Seek(0, SeekOrigin.End)
                stream.Write(bytes, 0, bytes.Length)
            Next
        End Using
    End Sub

    Private Shared Function EndsWith(stream As FileStream, tail As Byte()) As Boolean
        If stream.Length < tail.Length Then Return False
        Dim had(tail.Length - 1) As Byte
        stream.Seek(-tail.Length, SeekOrigin.End)
        stream.ReadExactly(had, 0, had.Length)
        Return had.SequenceEqual(tail)
    End Function

    Private Shared Function Format(entry As ActivityEvent, mode As LogMode, time As DateTime) As String
        Dim line As New StringBuilder(time.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture))
        line.Append(" "c).Append(Word(entry.Name))
        If entry.ActionId <> "" Then line.Append(" action=").Append(UsageStatistics.ActionKind(entry.ActionId))
        If entry.Operation <> "" Then line.Append(" kind=").Append(Word(entry.Operation))
        If entry.Items.HasValue Then line.Append(" items=").Append(entry.Items.Value.ToString(CultureInfo.InvariantCulture))
        If entry.Result <> "" Then line.Append(" result=").Append(Word(entry.Result))
        If entry.Seconds.HasValue Then line.Append(" seconds=").Append(Math.Max(0, entry.Seconds.Value).ToString("0.0", CultureInfo.InvariantCulture))
        If mode <> LogMode.Full Then Return line.ToString()

        If Not String.IsNullOrEmpty(entry.Folder) Then line.Append(" folder=").Append(If(Secret(entry.Folder, entry.Program), PasswordMarker, Quoted(entry.Folder)))
        If entry.Names IsNot Nothing Then
            Dim all = entry.Names.Where(Function(n) Not String.IsNullOrEmpty(n)).ToList()
            If all.Count > 0 Then
                Dim kept = all.Take(NamesKept).Select(Function(n) If(Secret(n, entry.Program), PasswordMarker, n))
                line.Append(" names=").Append(Quoted(String.Join(" | ", kept)))
                If all.Count > NamesKept Then line.Append(" of=").Append(all.Count.ToString(CultureInfo.InvariantCulture))
            End If
        End If
        If Not String.IsNullOrEmpty(entry.Command) Then
            line.Append(" command=").Append(If(Secret(entry.Command, entry.Program), PasswordMarker, Quoted(entry.Command)))
        End If
        If Not String.IsNullOrEmpty(entry.ErrorText) Then
            line.Append(" error=").Append(If(Secret(entry.ErrorText, entry.Program), PasswordMarker, Quoted(entry.ErrorText)))
        End If
        Return line.ToString()
    End Function

    ' Also asked of a folder or name: a typed FileDO run keeps its command line as the destination.
    ' A typed line names its program first ("7z a -px ..", also as a quoted path), whatever the caller
    ' resolved. An address may carry one as well: "ftp://user:password@host".
    Private Shared Function Secret(text As String, program As String) As Boolean
        If Regex.IsMatch(text, "://[^/\s@]*:[^/\s@]+@") Then Return True
        Dim first = Regex.Match(text, "^\s*(""[^""]*""|\S*)").Groups(1).Value
        Return BarSecrets.HasPassword(text, program) OrElse BarSecrets.HasPassword(text, first)
    End Function

    Private Shared Function Word(text As String) As String
        Return If(text IsNot Nothing AndAlso Regex.IsMatch(text, "^[A-Za-z0-9.\-]{1,40}\z"), text, "other")
    End Function

    Private Shared Function Quoted(text As String) As String
        If text.Length > TextKept Then text = text.Substring(0, TextKept) & ".."
        Return """" & Regex.Replace(text, "[\x00-\x1F\x85\u2028\u2029]+", " ").Replace(""""c, "'"c) & """"
    End Function

    ' ---- the public operations ----------------------------------------------------------------------

    ' The log's day files, oldest first. Nothing else in the folder is ever listed or deleted.
    Public Function Files() As List(Of String)
        Try
            If Not Directory.Exists(_folder) Then Return New List(Of String)()
            Return Directory.EnumerateFiles(_folder, "activity-*.log").
                Where(Function(f) DayOf(f) IsNot Nothing).
                OrderBy(Function(f) DayOf(f), StringComparer.Ordinal).ToList()
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            Return New List(Of String)()
        End Try
    End Function

    ' Deletes every day before the date and keeps that day. False: a file could not be deleted.
    Public Function TrimBefore([date] As DateTime) As Boolean
        Dim first = DayWord([date])
        Return Delete(Function(day) String.CompareOrdinal(day, first) < 0,
                      Function(written) written.Date < [date].Date)
    End Function

    Public Function Clear() As Boolean
        Return Delete(Function(day) True, Function(written) True)
    End Function

    ' Keeps today and keepDays days before it; 0 cleans nothing.
    Public Function AutoClean(keepDays As Integer) As Boolean
        If keepDays <= 0 Then Return True
        Return TrimBefore(_now().Date.AddDays(-Math.Min(keepDays, MaxKeepDays)))
    End Function

    Private Function Delete(dayGoes As Func(Of String, Boolean), errorsGo As Func(Of DateTime, Boolean)) As Boolean
        Dim all = True
        Dim done = False
        SyncLock _diskLock
            WriteQueued()
            Try
                Locked(Sub()
                           Dim goes = Files().Where(Function(f) dayGoes(DayOf(f))).ToList()
                           If File.Exists(ErrorsFile) AndAlso errorsGo(File.GetLastWriteTime(ErrorsFile)) Then goes.Add(ErrorsFile)
                           For Each old In goes
                               Try
                                   File.Delete(old)
                               Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                                   all = False
                               End Try
                           Next
                           done = True
                       End Sub)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
        End SyncLock
        Return done AndAlso all
    End Function

    ' Two Commander processes write and delete one at a time.
    Private Sub Locked(work As Action)
        Using gate As New Mutex(False, _mutexName)
            Try
                If Not gate.WaitOne(TimeSpan.FromSeconds(5)) Then Return
            Catch ex As AbandonedMutexException
                ' The other process ended while holding it; its last line may be cut.
            End Try
            Try
                work()
            Finally
                gate.ReleaseMutex()
            End Try
        End Using
    End Sub

    Private Shared Function DayOf(file As String) As String
        Dim match = Regex.Match(Path.GetFileName(file), "^activity-(\d{4}-\d{2}-\d{2})\.log\z", RegexOptions.IgnoreCase)
        Dim day As DateTime
        If Not match.Success OrElse Not DateTime.TryParseExact(match.Groups(1).Value, "yyyy-MM-dd", CultureInfo.InvariantCulture,
                                                               DateTimeStyles.None, day) Then Return Nothing
        Return match.Groups(1).Value
    End Function

    Private Shared Function DayWord([date] As DateTime) As String
        Return [date].ToString("yyyy-MM-dd", CultureInfo.InvariantCulture)
    End Function
End Class
