Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Threading
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' Window-scoped job & command session lifecycle, batched log streaming hub,
' and non-sensitive KeepInput persistence across page switches (APP-BEHAVIOUR rule 3).

Public NotInheritable Class LogStreamHub
    Implements IDisposable

    Public Const MaxBufferedLines As Integer = 10000
    Public Const BatchDrainLimit As Integer = 2500

    Private ReadOnly _dispatcher As Dispatcher
    Private ReadOnly _pending As New ConcurrentQueue(Of String)()
    Private ReadOnly _ringGate As New Object()
    Private ReadOnly _ring As New Queue(Of String)(MaxBufferedLines)
    Private ReadOnly _timer As DispatcherTimer
    Private _totalReceived As Long = 0
    Private _disposed As Boolean = False

    Public Event BatchAppended(lines As IReadOnlyList(Of String))
    Public Event Cleared()

    Public Sub New(Optional uiDispatcher As Dispatcher = Nothing)
        _dispatcher = If(uiDispatcher, Dispatcher.CurrentDispatcher)
        _timer = New DispatcherTimer(DispatcherPriority.Background, _dispatcher) With {
            .Interval = TimeSpan.FromMilliseconds(40)
        }
        AddHandler _timer.Tick, AddressOf OnTick
    End Sub

    Public ReadOnly Property TotalReceivedLines As Long
        Get
            Return Interlocked.Read(_totalReceived)
        End Get
    End Property

    Public ReadOnly Property BufferedCount As Integer
        Get
            SyncLock _ringGate
                Return _ring.Count
            End SyncLock
        End Get
    End Property

    Public Sub Clear()
        Dim dummy As String = Nothing
        While _pending.TryDequeue(dummy)
        End While
        SyncLock _ringGate
            _ring.Clear()
        End SyncLock
        Interlocked.Exchange(_totalReceived, 0L)
        If _dispatcher.CheckAccess() Then
            RaiseEvent Cleared()
        Else
            _dispatcher.BeginInvoke(Sub() RaiseEvent Cleared())
        End If
    End Sub

    Public Sub Enqueue(line As String)
        If _disposed OrElse line Is Nothing Then Return
        _pending.Enqueue(line)
        Interlocked.Increment(_totalReceived)
    End Sub

    Public Sub EnqueueMany(lines As IEnumerable(Of String))
        If _disposed OrElse lines Is Nothing Then Return
        Dim n As Long = 0
        For Each line In lines
            If line Is Nothing Then Continue For
            _pending.Enqueue(line)
            n += 1
        Next
        If n > 0 Then Interlocked.Add(_totalReceived, n)
    End Sub

    Public Sub Start()
        If _disposed Then Return
        If _dispatcher.CheckAccess() Then
            If Not _timer.IsEnabled Then _timer.Start()
        Else
            _dispatcher.BeginInvoke(Sub()
                                        If Not _disposed AndAlso Not _timer.IsEnabled Then _timer.Start()
                                    End Sub)
        End If
    End Sub

    Public Sub [Stop]()
        If _dispatcher.CheckAccess() Then
            _timer.Stop()
            FlushNow()
        Else
            _dispatcher.BeginInvoke(Sub()
                                        _timer.Stop()
                                        FlushNow()
                                    End Sub)
        End If
    End Sub

    Public Sub FlushNow()
        DrainBatch(Integer.MaxValue)
    End Sub

    Public Function SnapshotLines() As IReadOnlyList(Of String)
        SyncLock _ringGate
            Return _ring.ToArray()
        End SyncLock
    End Function

    Private Sub OnTick(sender As Object, e As EventArgs)
        DrainBatch(BatchDrainLimit)
    End Sub

    Private Sub DrainBatch(limit As Integer)
        If _pending.IsEmpty Then Return
        Dim batch As New List(Of String)(Math.Min(limit, 512))
        Dim line As String = Nothing
        While batch.Count < limit AndAlso _pending.TryDequeue(line)
            batch.Add(line)
        End While
        If batch.Count = 0 Then Return

        SyncLock _ringGate
            For Each item In batch
                If _ring.Count >= MaxBufferedLines Then _ring.Dequeue()
                _ring.Enqueue(item)
            Next
        End SyncLock

        RaiseEvent BatchAppended(batch)
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        If _dispatcher.CheckAccess() Then
            _timer.Stop()
        Else
            _dispatcher.BeginInvoke(Sub() _timer.Stop())
        End If
    End Sub

End Class

' Non-sensitive form memory across page switches (FILEDO-0249).
' Credentials, typed confirmation words, and destructive dispositions are NEVER stored here.
Public NotInheritable Class KeptJobInput
    Public Property Target As String = ""
    Public Property TargetDrive As String = ""
    ' Read from an old run report: only the two paths are known, every other control keeps what it shows.
    Public Property PathsOnly As Boolean = False
    Public Property SecondTarget As String = ""
    Public Property Size As String = ""
    Public Property PresetIndex As Integer = 0
    Public Property AutoDel As Boolean = False
    Public Property NoDel As Boolean = False
    Public Property ShortFlag As Boolean = False
    Public Property Verify As Boolean = False
    Public Property ProbeFix As Boolean = False
    Public Property ForceFormat As Boolean = False
    Public Property NoHist As Boolean = False
    Public Property DupRule As Integer = 0
    Public Property CmpRule As Integer = 0
    Public Property CopyStrategy As Integer = 0
    Public Property CopyResume As Boolean = False
    Public Property RunModeTurbo As Boolean = False
    Public Property RunModeBackground As Boolean = False
    Public Property RunModeVerified As Boolean = False
    Public Property DupMove As Boolean = False
    Public Property DupMovePath As String = ""
    Public Property DupListChecked As Boolean = False
    Public Property DupListPath As String = "duplicates.lst"
    Public Property DupQuiet As Boolean = False

    ' Clean page, Prune mode (FILEDO-1238)
    Public Property PruneMode As Boolean = False
    Public Property PruneRules As PrunePreset = Nothing

    ' Backup non-sensitive options
    Public Property BackupLevelIndex As Integer = 0
    Public Property BackupSealed As Boolean = False
    Public Property BackupKeepZip As Boolean = False
    Public Property BackupSkipLinks As Boolean = False
    Public Property BackupGen As String = ""
    Public Property BackupKeepDays As String = ""
    Public Property BackupKeepMonthly As Boolean = False
    Public Property BackupStem As String = ""
    Public Property BackupRootConsent As Boolean = False
    Public Property RestoreSuffix As Boolean = True

    ' Check non-sensitive flags (29 flags by name -> string/bool value)
    Public Property CheckFlags As Dictionary(Of String, String) = Nothing

    ' Disk non-sensitive options
    Public Property DiskSize As String = ""
    Public Property DiskProfile As String = "plain"
    Public Property DiskLabel As String = ""
    Public Property DiskFileSystem As String = "ntfs"
    Public Property DiskReadOnly As Boolean = False
    Public Property DiskLetter As String = ""
    Public Property DiskExportForm As String = "raw"
    Public Property DiskDest As String = ""
    Public Property DiskNoPass As Boolean = False
    Public Property DiskAutoOn As Boolean = True
    Public Property DiskRemember As Boolean = True
    Public Property DiskName As String = ""
    Public Property DiskShowMounted As Boolean = False

    ' Inspect (list / sizes / hash / find-text / text-info) non-sensitive options (FILEDO-0305, FILEDO-0781)
    Public Property InspectMode As String = "list"
    Public Property InspectNamePattern As String = ""
    Public Property InspectNewer As String = ""
    Public Property InspectOlder As String = ""
    Public Property InspectMinSize As String = ""
    Public Property InspectMaxSize As String = ""
    Public Property InspectSortIndex As Integer = 0
    Public Property InspectOrderIndex As Integer = 0
    Public Property InspectListLimit As String = ""
    Public Property InspectListDepth As String = ""
    Public Property InspectSizesDepth As String = ""
    Public Property InspectSizesLimit As String = ""
    Public Property InspectHashAlgoIndex As Integer = 0
    Public Property InspectHashAction As String = "compute"
    Public Property InspectHashExpect As String = ""
    Public Property InspectHashFile As String = ""
    Public Property InspectHashForce As Boolean = False
    Public Property InspectFindPattern As String = ""
    Public Property InspectFindIgnoreCase As Boolean = True
    Public Property InspectFindRegex As Boolean = False
    Public Property InspectFindFilesOnly As Boolean = False
    Public Property InspectFindNamePattern As String = ""
    Public Property InspectFindDepth As String = ""
    Public Property InspectFindMaxMatches As String = ""
    Public Property InspectFindEncodingIndex As Integer = 0
    Public Property InspectTextShowIndex As Integer = 0
    Public Property InspectTextIncludeBinary As Boolean = False
    Public Property InspectTextNamePattern As String = ""
    Public Property InspectTextDepth As String = ""
    Public Property InspectTextLimit As String = ""
    Public Property InspectTextEncodingIndex As Integer = 0
    Public Property InspectDataFormatIndex As Integer = 0
    Public Property InspectDataEncodingIndex As Integer = 0
End Class

Public NotInheritable Class JobRunState
    Implements IDisposable

    Private Const StopGraceSeconds As Integer = 10

    Private ReadOnly _dispatcher As Dispatcher
    Private ReadOnly _runner As New CliRunner()
    Private ReadOnly _logHub As LogStreamHub
    Private ReadOnly _elapsedTimer As DispatcherTimer
    Private ReadOnly _graceTimer As DispatcherTimer
    Private _disposed As Boolean = False

    Public Event StateChanged()
    Public Event RunCompleted(res As CliRunResult)

    Public Sub New(Optional uiDispatcher As Dispatcher = Nothing)
        _dispatcher = If(uiDispatcher, Dispatcher.CurrentDispatcher)
        _logHub = New LogStreamHub(_dispatcher)
        _elapsedTimer = New DispatcherTimer(DispatcherPriority.Background, _dispatcher) With {
            .Interval = TimeSpan.FromMilliseconds(500)
        }
        AddHandler _elapsedTimer.Tick, Sub() RaiseStateChanged()
        _graceTimer = New DispatcherTimer(DispatcherPriority.Normal, _dispatcher) With {
            .Interval = TimeSpan.FromSeconds(StopGraceSeconds)
        }
        AddHandler _graceTimer.Tick, AddressOf OnStopGraceElapsed

        AddHandler _runner.OutputLineReceived,
            Sub(line, isErr)
                _logHub.Enqueue(line)
            End Sub
        AddHandler _runner.NoteReported,
            Sub(msg)
                _logHub.Enqueue("[note] " & msg)
            End Sub
        AddHandler _runner.StepChanged,
            Sub(stepName, desc)
                Dim txt = StepDisplayText(ActiveVerb, stepName, desc)
                PostToUi(Sub()
                             CurrentStepText = txt
                             RaiseStateChanged()
                         End Sub)
            End Sub
        AddHandler _runner.ProgressReported,
            Sub(p)
                PostToUi(Sub()
                             CurrentProgress = p
                             RaiseStateChanged()
                         End Sub)
            End Sub
    End Sub

    Public ReadOnly Property Runner As CliRunner
        Get
            Return _runner
        End Get
    End Property

    Public ReadOnly Property LogHub As LogStreamHub
        Get
            Return _logHub
        End Get
    End Property

    Public Property IsRunning As Boolean = False
    Public Property HasUnreadVerdict As Boolean = False
    Public Property ActiveJobId As String = ""
    Public Property ActiveJobLabel As String = ""
    Public Property ActiveVerb As String = ""
    Public Property IsDisk As Boolean = False
    Public Property IsFdsec As Boolean = False
    Public Property IsRevealing As Boolean = False
    Public Property DiskShowMounted As Boolean = False
    Public Property LastRunTarget As String = ""
    Public Property CurrentStateKey As String = "shell_state_idle"
    Public Property CurrentStepText As String = ""
    Public Property CurrentProgress As CliProgressInfo = Nothing
    Public Property StartedAt As DateTime = DateTime.MinValue
    Public Property EndNowOffered As Boolean = False
    Public Property LastResult As CliRunResult = Nothing
    Public Property IsPageVisible As Boolean = False

    Public ReadOnly Property HoldsRunOrUnseenResult As Boolean
        Get
            Return IsRunning OrElse HasUnreadVerdict
        End Get
    End Property

    Public ReadOnly Property Elapsed As TimeSpan
        Get
            If StartedAt = DateTime.MinValue Then Return TimeSpan.Zero
            If LastResult IsNot Nothing AndAlso Not IsRunning Then Return LastResult.Duration
            Return DateTime.Now - StartedAt
        End Get
    End Property

    Public Sub SetActiveJobVisible(jobId As String, visible As Boolean)
        If String.Equals(ActiveJobId, jobId, StringComparison.Ordinal) OrElse visible Then
            IsPageVisible = visible
        End If
        If visible AndAlso String.Equals(ActiveJobId, jobId, StringComparison.Ordinal) AndAlso HasUnreadVerdict Then
            HasUnreadVerdict = False
        End If
    End Sub

    Public Sub MarkResultSeen()
        If HasUnreadVerdict Then
            HasUnreadVerdict = False
            RaiseStateChanged()
        End If
    End Sub

    Public Sub ClearVerdict()
        If IsRunning Then Return
        LastResult = Nothing
        HasUnreadVerdict = False
        CurrentStateKey = "shell_state_idle"
        CurrentStepText = ""
        CurrentProgress = Nothing
        RaiseStateChanged()
    End Sub

    Public Async Function StartRunAsync(jobId As String, jobLabel As String, verb As String,
                                        isDisk As Boolean, isFdsec As Boolean, isRevealing As Boolean,
                                        diskShowMounted As Boolean, lastTarget As String,
                                        args As IEnumerable(Of String),
                                        Optional envVars As Dictionary(Of String, String) = Nothing,
                                        Optional elevate As Boolean = False,
                                        Optional dupResultPlanPath As String = "") As Task(Of CliRunResult)
        If IsRunning Then Return Nothing
        IsRunning = True
        HasUnreadVerdict = False
        ActiveJobId = If(jobId, "")
        ActiveJobLabel = If(jobLabel, "")
        ActiveVerb = If(verb, "")
        Me.IsDisk = isDisk
        Me.IsFdsec = isFdsec
        Me.IsRevealing = isRevealing
        Me.DiskShowMounted = diskShowMounted
        Me.LastRunTarget = If(lastTarget, "")
        CurrentStateKey = "shell_state_running"
        CurrentStepText = If(isRevealing, Localization.T("shell_fdsec_reveal_running"), Localization.T("shell_step_starting"))
        CurrentProgress = Nothing
        StartedAt = DateTime.Now
        EndNowOffered = False
        LastResult = Nothing

        _logHub.Clear()
        _logHub.Start()
        _elapsedTimer.Start()
        RaiseStateChanged()

        ' A file preview answers with the file's own values: none of them is written down (FILEDO-1337).
        _runner.KeepOutput = (verb <> "data")
        Dim res = Await _runner.ExecuteAsync(args, envVars:=envVars, elevate:=elevate)
        If res IsNot Nothing Then
            Await LoadResultInlineDetailsAsync(jobId, res, dupResultPlanPath)
            res.Checkup = CheckupCard.TakeFrom(args)
            If String.Equals(jobId, "rail_job_info", StringComparison.Ordinal) AndAlso
               String.Equals(verb, "info", StringComparison.Ordinal) AndAlso res.ExitCode = 0 AndAlso
               args IsNot Nothing AndAlso Not args.Contains("short") Then
                res.FileFacts = Await FileFacts.LoadAsync(lastTarget)
            End If
        ElseIf Not String.IsNullOrWhiteSpace(dupResultPlanPath) Then
            DeleteTempPlanQuietly(dupResultPlanPath)
        End If
        If ShouldAutoRegisterCreatedDisk(jobId, verb, res, lastTarget) Then
            Await AutoRegisterCreatedDiskAsync(lastTarget)
        End If

        _elapsedTimer.Stop()
        _graceTimer.Stop()
        EndNowOffered = False
        _logHub.Stop()
        IsRunning = False
        LastResult = res
        HasUnreadVerdict = Not IsPageVisible
        CurrentStateKey = ""
        RaiseStateChanged()
        RaiseEvent RunCompleted(res)
        Return res
    End Function

    Private Shared Async Function LoadResultInlineDetailsAsync(jobId As String, res As CliRunResult, dupResultPlanPath As String) As Task
        If Not String.IsNullOrWhiteSpace(dupResultPlanPath) Then
            Dim planPath = dupResultPlanPath
            Dim okVerdict = res.ExitCode = 0 AndAlso
                            (String.Equals(res.Verdict, "Done", StringComparison.OrdinalIgnoreCase) OrElse
                             String.Equals(res.Verdict, "Passed", StringComparison.OrdinalIgnoreCase))
            Await Task.Run(
                Sub()
                    Try
                        If okVerdict AndAlso System.IO.File.Exists(planPath) Then
                            res.DuplicatePlan = DuplicatePreviewPlan.LoadFromFile(planPath)
                        End If
                    Finally
                        DeleteTempPlanQuietly(planPath)
                    End Try
                End Sub)
        End If

        If String.Equals(jobId, "rail_job_compare", StringComparison.Ordinal) AndAlso
           res.ResultInfo IsNot Nothing AndAlso res.ResultInfo.Reports IsNot Nothing AndAlso res.ResultInfo.Reports.Count > 0 Then
            Dim reportsCopy = New List(Of String)(res.ResultInfo.Reports)
            Await Task.Run(
                Sub()
                    For Each rawPath In reportsCopy
                        Dim p = If(rawPath, "").Trim()
                        If p = "" OrElse Not System.IO.File.Exists(p) Then Continue For
                        Dim parsed = CompareReportSummary.LoadFromFile(p)
                        If parsed IsNot Nothing AndAlso parsed.TotalCount > 0 Then
                            res.CompareSummary = parsed
                            Exit For
                        End If
                    Next
                End Sub)
        End If
    End Function

    Private Shared Sub DeleteTempPlanQuietly(path As String)
        If String.IsNullOrWhiteSpace(path) Then Return
        Try
            If System.IO.File.Exists(path) Then System.IO.File.Delete(path)
        Catch
        End Try
    End Sub

    Public Shared Function StepDisplayText(verb As String, stepName As String, desc As String) As String
        If String.Equals(verb, "checkup", StringComparison.OrdinalIgnoreCase) Then
            Select Case If(stepName, "").ToLowerInvariant()
                Case "checkup-info" : Return Localization.T("shell_checkup_step_info")
                Case "checkup-speed" : Return Localization.T("shell_checkup_step_speed")
                Case "checkup-capacity" : Return Localization.T("shell_checkup_step_capacity")
                Case "write" : Return Localization.T("shell_checkup_step_capacity_write")
                Case "verify" : Return Localization.T("shell_checkup_step_capacity_verify")
            End Select
        End If
        Return If(String.IsNullOrEmpty(desc), stepName, desc)
    End Function

    Public Function RequestStop() As Boolean
        If Not IsRunning Then Return False
        If EndNowOffered Then
            ShellLog.Info("the user ended a run that had not stopped")
            _runner.ForceKill()
            Return False
        End If
        _runner.RequestStop()
        CurrentStateKey = "shell_state_stopping"
        CurrentStepText = If(IsFdsec AndAlso ActiveVerb = "reveal",
                             Localization.T("shell_fdsec_removing_copy"),
                             Localization.T("shell_stop_requested"))
        _graceTimer.Stop()
        _graceTimer.Start()
        RaiseStateChanged()
        Return True
    End Function

    Public Sub ForceKill()
        If IsRunning Then _runner.ForceKill()
    End Sub

    Private Sub OnStopGraceElapsed(sender As Object, e As EventArgs)
        _graceTimer.Stop()
        If Not IsRunning Then Return
        EndNowOffered = True
        CurrentStepText = Localization.T("shell_stop_not_honoured")
        RaiseStateChanged()
    End Sub

    Public Shared Function ShouldAutoRegisterCreatedDisk(jobId As String, verb As String, res As CliRunResult, targetPath As String) As Boolean
        If Not String.Equals(jobId, "rail_job_vd_new", StringComparison.Ordinal) Then Return False
        If Not String.Equals(verb, "new", StringComparison.OrdinalIgnoreCase) Then Return False
        If res Is Nothing OrElse res.ExitCode <> 0 Then Return False
        If Not (String.Equals(res.Verdict, "Done", StringComparison.OrdinalIgnoreCase) OrElse
                String.Equals(res.Verdict, "Passed", StringComparison.OrdinalIgnoreCase)) Then Return False
        Dim trimmed = If(targetPath, "").Trim()
        Return DiskCommands.IsFddPath(trimmed)
    End Function

    Public Shared Function BuildAutoRegisterArgs(targetPath As String, snap As DiskSnapshot) As List(Of String)
        Dim trimmed = If(targetPath, "").Trim()
        If Not DiskCommands.IsFddPath(trimmed) Then Return Nothing
        Dim fullPath = trimmed
        Try
            fullPath = System.IO.Path.GetFullPath(trimmed)
        Catch
        End Try
        Dim taken As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        If snap IsNot Nothing AndAlso snap.Disks IsNot Nothing Then
            For Each d In snap.Disks
                If d Is Nothing OrElse Not d.Registered Then Continue For
                If Not String.IsNullOrEmpty(d.Path) Then
                    Dim regPath = d.Path
                    Try
                        regPath = System.IO.Path.GetFullPath(d.Path)
                    Catch
                    End Try
                    If String.Equals(regPath, fullPath, StringComparison.OrdinalIgnoreCase) Then Return Nothing
                End If
                If d.Name <> "" Then taken.Add(d.Name)
            Next
        End If
        Dim stem = System.IO.Path.GetFileNameWithoutExtension(fullPath)
        Dim chosen = DiskSmallDialogs.SuggestDiskName(stem, taken)
        If String.IsNullOrWhiteSpace(chosen) Then Return Nothing
        Return DiskCommands.Build("add", fullPath, New DiskOptions With {.Remember = True, .Name = chosen})
    End Function

    Private Async Function AutoRegisterCreatedDiskAsync(targetPath As String) As Task
        Dim trimmed = If(targetPath, "").Trim()
        If Not System.IO.File.Exists(trimmed) Then Return
        Try
            Dim snap = Await Task.Run(Function()
                                          Dim prob = ""
                                          Return DiskStateProbe.Read(prob)
                                      End Function)
            Dim addArgs = BuildAutoRegisterArgs(trimmed, snap)
            If addArgs Is Nothing OrElse addArgs.Count = 0 Then Return
            Using regRunner As New CliRunner()
                Dim regRes = Await regRunner.ExecuteAsync(addArgs)
                If regRes Is Nothing OrElse regRes.ExitCode <> 0 Then
                    ShellLog.Info("register created disk " & trimmed & ": exit " &
                                  If(regRes Is Nothing, "-1", regRes.ExitCode.ToString(System.Globalization.CultureInfo.InvariantCulture)))
                End If
            End Using
        Catch ex As Exception
            ShellLog.Write("register created disk", ex)
        End Try
    End Function

    Friend Sub BeginSyntheticRunForTest(jobId As String, label As String, verb As String, Optional pageVisible As Boolean = True)
        IsRunning = True
        HasUnreadVerdict = False
        ActiveJobId = jobId
        ActiveJobLabel = label
        ActiveVerb = verb
        IsPageVisible = pageVisible
        CurrentStateKey = "shell_state_running"
        CurrentStepText = Localization.T("shell_step_starting")
        StartedAt = DateTime.Now
        EndNowOffered = False
        LastResult = Nothing
        _logHub.Clear()
        RaiseStateChanged()
    End Sub

    Friend Sub CompleteSyntheticRunForTest(res As CliRunResult, pageVisible As Boolean)
        IsRunning = False
        IsPageVisible = pageVisible
        LastResult = res
        HasUnreadVerdict = Not pageVisible
        EndNowOffered = False
        CurrentStateKey = ""
        _logHub.FlushNow()
        RaiseStateChanged()
        RaiseEvent RunCompleted(res)
    End Sub

    Friend Function RunInfoNow() As RunInfo
        If Not IsRunning Then Return Nothing
        Return New RunInfo With {
            .Place = RunSnapshot.WhereShell,
            .Verb = RunSnapshot.SafeToken(ActiveVerb, "job"),
            .State = RunSnapshot.StateRunning,
            .StepName = RunSnapshot.SafeToken(_runner.CurrentStep, ""),
            .Percent = _runner.CurrentPercent
        }
    End Function

    Private Sub PostToUi(work As Action)
        If _disposed Then Return
        If _dispatcher.CheckAccess() Then
            work()
        Else
            _dispatcher.BeginInvoke(work)
        End If
    End Sub

    Private Sub RaiseStateChanged()
        RaiseEvent StateChanged()
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        _elapsedTimer.Stop()
        _graceTimer.Stop()
        _logHub.Dispose()
        _runner.Dispose()
    End Sub

End Class

Public NotInheritable Class CommandRunState
    Implements IDisposable

    Private Const StopGraceSeconds As Integer = 10

    Private ReadOnly _dispatcher As Dispatcher
    Private ReadOnly _runner As New CliRunner()
    Private ReadOnly _logHub As LogStreamHub
    Private ReadOnly _elapsedTimer As DispatcherTimer
    Private ReadOnly _graceTimer As DispatcherTimer
    Private _disposed As Boolean = False

    Public Event StateChanged()
    Public Event RunCompleted(res As CliRunResult)

    Public Sub New(Optional uiDispatcher As Dispatcher = Nothing)
        _dispatcher = If(uiDispatcher, Dispatcher.CurrentDispatcher)
        _logHub = New LogStreamHub(_dispatcher)
        _elapsedTimer = New DispatcherTimer(DispatcherPriority.Background, _dispatcher) With {
            .Interval = TimeSpan.FromMilliseconds(500)
        }
        AddHandler _elapsedTimer.Tick, Sub() RaiseStateChanged()
        _graceTimer = New DispatcherTimer(DispatcherPriority.Normal, _dispatcher) With {
            .Interval = TimeSpan.FromSeconds(StopGraceSeconds)
        }
        AddHandler _graceTimer.Tick, AddressOf OnStopGraceElapsed

        AddHandler _runner.OutputLineReceived,
            Sub(line, isErr)
                _logHub.Enqueue(line)
            End Sub
        AddHandler _runner.NoteReported,
            Sub(msg)
                _logHub.Enqueue("[note] " & msg)
            End Sub
        AddHandler _runner.StepChanged,
            Sub(stepName, desc)
                Dim txt = If(String.IsNullOrEmpty(desc), stepName, desc)
                PostToUi(Sub()
                             CurrentStepText = txt
                             RaiseStateChanged()
                         End Sub)
            End Sub
        AddHandler _runner.ProgressReported,
            Sub(p)
                PostToUi(Sub()
                             CurrentProgress = p
                             RaiseStateChanged()
                         End Sub)
            End Sub
    End Sub

    Public ReadOnly Property Runner As CliRunner
        Get
            Return _runner
        End Get
    End Property

    Public ReadOnly Property LogHub As LogStreamHub
        Get
            Return _logHub
        End Get
    End Property

    Public Property IsRunning As Boolean = False
    Public Property HasUnreadVerdict As Boolean = False
    Public Property IsPageVisible As Boolean = False
    Public Property IsRevealing As Boolean = False
    Public Property VerdictState As String = ""
    Public Property CurrentProgress As CliProgressInfo = Nothing
    Public Property CurrentStepText As String = ""
    Public Property StartedAt As DateTime = DateTime.MinValue
    Public Property EndNowOffered As Boolean = False
    Public Property LastResult As CliRunResult = Nothing

    Public ReadOnly Property Elapsed As TimeSpan
        Get
            If StartedAt = DateTime.MinValue Then Return TimeSpan.Zero
            If LastResult IsNot Nothing AndAlso Not IsRunning Then Return LastResult.Duration
            Return DateTime.Now - StartedAt
        End Get
    End Property

    Public Async Function StartRunAsync(args As IEnumerable(Of String), isRevealing As Boolean,
                                        Optional envVars As Dictionary(Of String, String) = Nothing) As Task(Of CliRunResult)
        If IsRunning Then Return Nothing
        IsRunning = True
        HasUnreadVerdict = False
        Me.IsRevealing = isRevealing
        VerdictState = "running"
        CurrentProgress = Nothing
        CurrentStepText = ""
        StartedAt = DateTime.Now
        EndNowOffered = False
        LastResult = Nothing

        _logHub.Clear()
        _logHub.Start()
        _elapsedTimer.Start()
        RaiseStateChanged()

        Dim res = Await _runner.ExecuteAsync(args, envVars:=envVars)

        _elapsedTimer.Stop()
        _graceTimer.Stop()
        EndNowOffered = False
        _logHub.Stop()
        IsRunning = False
        LastResult = res
        VerdictState = If(res IsNot Nothing, res.Verdict, "")
        HasUnreadVerdict = Not IsPageVisible
        RaiseStateChanged()
        RaiseEvent RunCompleted(res)
        Return res
    End Function

    Public Function RequestStop() As Boolean
        If Not IsRunning Then Return False
        If EndNowOffered Then
            ShellLog.Info("the user ended a run that had not stopped")
            _runner.ForceKill()
            Return False
        End If
        _runner.RequestStop()
        VerdictState = "stopping"
        _graceTimer.Stop()
        _graceTimer.Start()
        RaiseStateChanged()
        Return True
    End Function

    Public Sub ForceKill()
        If IsRunning Then _runner.ForceKill()
    End Sub

    Public Sub MarkResultSeen()
        If HasUnreadVerdict Then
            HasUnreadVerdict = False
            RaiseStateChanged()
        End If
    End Sub

    Private Sub OnStopGraceElapsed(sender As Object, e As EventArgs)
        _graceTimer.Stop()
        If Not IsRunning Then Return
        EndNowOffered = True
        RaiseStateChanged()
    End Sub

    Friend Function RunInfoNow() As RunInfo
        If Not IsRunning Then Return Nothing
        Return New RunInfo With {
            .Place = RunSnapshot.WhereShell,
            .Verb = "command",
            .State = RunSnapshot.StateRunning,
            .StepName = RunSnapshot.SafeToken(_runner.CurrentStep, ""),
            .Percent = _runner.CurrentPercent
        }
    End Function

    Private Sub PostToUi(work As Action)
        If _disposed Then Return
        If _dispatcher.CheckAccess() Then
            work()
        Else
            _dispatcher.BeginInvoke(work)
        End If
    End Sub

    Private Sub RaiseStateChanged()
        RaiseEvent StateChanged()
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        _elapsedTimer.Stop()
        _graceTimer.Stop()
        _logHub.Dispose()
        _runner.Dispose()
    End Sub

End Class

Public NotInheritable Class JobSessionController
    Implements IDisposable

    ' Volatile window-scoped Command-page credential buffer (FILEDO-0854).
    ' Lives only in memory for the current window session; never written to ShellSettings, registry, or disk.
    Public NotInheritable Class VolatileCommandCredential
        Public Property Op As String = ""
        Public Property Password As String = ""
        Public Property Confirm As String = ""
        Public Property Revealed As Boolean = False

        Public Sub Clear()
            Op = ""
            Password = ""
            Confirm = ""
            Revealed = False
        End Sub
    End Class

    Private ReadOnly _dispatcher As Dispatcher
    Private ReadOnly _jobRun As JobRunState
    Private ReadOnly _commandRun As CommandRunState
    Private ReadOnly _keptInputs As New Dictionary(Of String, KeptJobInput)(StringComparer.Ordinal)
    Private ReadOnly _commandCredential As New VolatileCommandCredential()

    Private _closeWhenIdle As Boolean = False
    Private _stopAskedAt As DateTime = DateTime.MinValue
    Private _busyNotice As String = ""

    Public Event StateChanged()
    Public Event RunFinished()
    Public Event DupPreviewChanged()

    Public Property PendingCommandLine As String = Nothing
    Public Property PendingCommandCredential As String = Nothing
    Public Property PendingCommandOp As String = Nothing
    Public Property PendingCommandTarget As String = Nothing
    Public Property PendingJobId As String = Nothing
    Public Property PendingJobTarget As String = Nothing
    Public Property PendingJobPreset As String = Nothing
    Public Property PendingDiskDecision As DiskRoute.Decision = Nothing
    Public Property PendingAutoRun As Boolean = False
    Public Property ActiveDupPreviewScan As PendingDuplicateCleanup = Nothing
    Public Property PendingDupPreview As PendingDuplicateCleanup = Nothing

    Public Property ActiveShellWindow As KitWindow = Nothing

    Public Sub New(Optional uiDispatcher As Dispatcher = Nothing)
        _dispatcher = If(uiDispatcher, Dispatcher.CurrentDispatcher)
        _jobRun = New JobRunState(_dispatcher)
        _commandRun = New CommandRunState(_dispatcher)
        AddHandler _jobRun.StateChanged, AddressOf OnAnyRunStateChanged
        AddHandler _jobRun.RunCompleted, AddressOf OnJobRunFinished
        AddHandler _commandRun.StateChanged, AddressOf OnAnyRunStateChanged
        AddHandler _commandRun.RunCompleted, AddressOf OnCommandRunFinished
    End Sub

    Public Sub ClearPendingDupPreview(Optional deleteTempFiles As Boolean = True)
        Dim old = PendingDupPreview
        PendingDupPreview = Nothing
        If deleteTempFiles AndAlso old IsNot Nothing Then
            old.CleanupTempFiles()
        End If
        RaiseEvent DupPreviewChanged()
    End Sub

    Public ReadOnly Property JobRun As JobRunState
        Get
            Return _jobRun
        End Get
    End Property

    Public ReadOnly Property CommandRun As CommandRunState
        Get
            Return _commandRun
        End Get
    End Property

    Public ReadOnly Property ClosePending As Boolean
        Get
            Return _closeWhenIdle
        End Get
    End Property

    Public Sub CancelPendingClose()
        _closeWhenIdle = False
    End Sub

    Public Property BusyNotice As String
        Get
            Return _busyNotice
        End Get
        Set(value As String)
            _busyNotice = If(value, "")
            RaiseEvent StateChanged()
        End Set
    End Property

    Public Sub SaveKeptInput(jobId As String, input As KeptJobInput)
        If String.IsNullOrEmpty(jobId) OrElse input Is Nothing OrElse _jobRun.IsRunning Then Return
        _keptInputs(jobId) = input
    End Sub

    Public Function TakeKeptInput(jobId As String) As KeptJobInput
        If String.IsNullOrEmpty(jobId) Then Return Nothing
        Dim found As KeptJobInput = Nothing
        If _keptInputs.TryGetValue(jobId, found) Then
            _keptInputs.Remove(jobId)
            Return found
        End If
        Return Nothing
    End Function

    Public Function HasKeptInput(jobId As String) As Boolean
        Return Not String.IsNullOrEmpty(jobId) AndAlso _keptInputs.ContainsKey(jobId)
    End Function

    Public Sub ForgetInput(jobId As String)
        If Not String.IsNullOrEmpty(jobId) Then _keptInputs.Remove(jobId)
    End Sub

    Public Sub SaveCommandCredential(op As String, password As String, confirm As String, revealed As Boolean)
        If String.IsNullOrEmpty(op) OrElse
           (String.IsNullOrEmpty(password) AndAlso String.IsNullOrEmpty(confirm) AndAlso Not revealed) Then
            ClearCommandCredential()
            Return
        End If
        _commandCredential.Op = op
        _commandCredential.Password = If(password, "")
        _commandCredential.Confirm = If(confirm, "")
        _commandCredential.Revealed = revealed
    End Sub

    Public Function GetCommandCredential() As VolatileCommandCredential
        If String.IsNullOrEmpty(_commandCredential.Op) Then Return Nothing
        Return New VolatileCommandCredential With {
            .Op = _commandCredential.Op,
            .Password = _commandCredential.Password,
            .Confirm = _commandCredential.Confirm,
            .Revealed = _commandCredential.Revealed
        }
    End Function

    Public Sub ClearCommandCredential()
        _commandCredential.Clear()
    End Sub

    Public Function CanSwitchToJob(targetJobId As String, ByRef busyMessage As String) As Boolean
        busyMessage = ""
        If _jobRun.IsRunning AndAlso Not String.Equals(_jobRun.ActiveJobId, targetJobId, StringComparison.Ordinal) Then
            busyMessage = Localization.Format(Localization.T("shell_busy_fmt"), _jobRun.ActiveJobLabel)
            Return False
        End If
        Return True
    End Function

    Public Function AnyRunActive() As Boolean
        Return _jobRun.IsRunning OrElse _commandRun.IsRunning
    End Function

    Friend Function Runs() As List(Of RunInfo)
        Dim list As New List(Of RunInfo)()
        Dim j = _jobRun.RunInfoNow()
        If j IsNot Nothing Then list.Add(j)
        Dim c = _commandRun.RunInfoNow()
        If c IsNot Nothing Then list.Add(c)
        Return list
    End Function

    Public Function StopRuns() As Integer
        Dim asked = 0
        If _jobRun.RequestStop() Then asked += 1
        If _commandRun.RequestStop() Then asked += 1
        Return asked
    End Function

    Public Sub ForceEndAll()
        _jobRun.ForceKill()
        _commandRun.ForceKill()
    End Sub

    Public Sub RequestCleanOn(target As String, session As IPageSession)
        ForgetInput("rail_job_clean")
        PendingJobId = "rail_job_clean"
        PendingJobTarget = If(target, "")
        PendingJobPreset = ""
        session?.Navigate("rail_job_clean", Nothing)
    End Sub

    Public Sub RequestDiskJob(jobKey As String, target As String, preset As String, Optional session As IPageSession = Nothing)
        ForgetInput(jobKey)
        PendingJobId = jobKey
        PendingJobTarget = If(target, "")
        PendingJobPreset = If(preset, "")
        If session IsNot Nothing Then
            session.Navigate(jobKey, Nothing)
        ElseIf ActiveShellWindow IsNot Nothing Then
            ActiveShellWindow.Navigate(jobKey, Nothing)
        End If
    End Sub

    Public Sub RequestOpenInCommand(cmd As String, credential As String, session As IPageSession)
        PendingCommandLine = If(cmd, "")
        PendingCommandCredential = If(credential, "")
        PendingCommandOp = Nothing
        session?.Navigate("rail_job_command", Nothing)
    End Sub

    Public Sub RequestUseOperation(word As String, session As IPageSession, Optional target As String = Nothing)
        PendingCommandOp = If(word, "")
        PendingCommandTarget = target
        PendingCommandLine = Nothing
        PendingCommandCredential = Nothing
        session?.Navigate("rail_job_command", Nothing)
    End Sub

    Public Function StatusLineNow() As StatusLine
        If _closeWhenIdle AndAlso AnyRunActive() Then
            Return New StatusLine With {
                .Text = Localization.T("shell_closing_after_stop"),
                .Tone = Tone.Warning
            }
        End If
        If Not String.IsNullOrEmpty(_busyNotice) AndAlso _jobRun.IsRunning Then
            Return New StatusLine With {
                .Text = _busyNotice,
                .Tone = Tone.Warning,
                .Command = GoToRunningCommand(_jobRun.ActiveJobId)
            }
        End If
        If _jobRun.IsRunning Then
            Dim pct As Double? = Nothing
            If _jobRun.CurrentProgress IsNot Nothing Then
                Dim pv = _jobRun.CurrentProgress.Percent()
                If pv >= 0 Then pct = pv / 100.0
            End If
            Return New StatusLine With {
                .Text = _jobRun.ActiveJobLabel & " - " & If(String.IsNullOrEmpty(_jobRun.CurrentStepText), Localization.T("shell_state_running"), _jobRun.CurrentStepText),
                .Tone = Tone.Info,
                .Fraction = pct,
                .Command = GoToRunningCommand(_jobRun.ActiveJobId)
            }
        End If
        If _commandRun.IsRunning Then
            Dim pct As Double? = Nothing
            If _commandRun.CurrentProgress IsNot Nothing Then
                Dim pv = _commandRun.CurrentProgress.Percent()
                If pv >= 0 Then pct = pv / 100.0
            End If
            Return New StatusLine With {
                .Text = Localization.T("rail_job_command") & " - " & Localization.T("shell_state_running"),
                .Tone = Tone.Info,
                .Fraction = pct,
                .Command = GoToRunningCommand("rail_job_command")
            }
        End If
        If _jobRun.HasUnreadVerdict AndAlso Not String.IsNullOrEmpty(_jobRun.ActiveJobId) Then
            Return New StatusLine With {
                .Text = _jobRun.ActiveJobLabel & " - " & VerdictCaption(_jobRun.LastResult),
                .Tone = VerdictTone(_jobRun.LastResult),
                .Command = GoToRunningCommand(_jobRun.ActiveJobId)
            }
        End If
        If _commandRun.HasUnreadVerdict Then
            Return New StatusLine With {
                .Text = Localization.T("rail_job_command") & " - " & VerdictCaption(_commandRun.LastResult),
                .Tone = VerdictTone(_commandRun.LastResult),
                .Command = GoToRunningCommand("rail_job_command")
            }
        End If
        Return Nothing
    End Function

    Public Function MayClose(ownerHandle As IntPtr) As Boolean
        If Not AnyRunActive() Then Return True
        If AppHost.Current IsNot Nothing AndAlso AppHost.Current.IsEndingSession Then
            StopRuns()
            Return True
        End If
        Dim dict = Localization.ForShell()
        Dim runName = RunningName()
        If _closeWhenIdle Then
            If (DateTime.Now - _stopAskedAt).TotalSeconds < 10 Then Return False
            Dim pickEnd = WpfShellDialogs.Ask(ownerHandle, DestructiveDialogs.EndRunNow(dict, runName))
            If pickEnd = 0 Then
                ShellLog.Info("close: the user ended a run that had not stopped")
                ForceEndAll()
            End If
            Return False
        End If

        Dim pick = WpfShellDialogs.Ask(ownerHandle, DestructiveDialogs.StopAndClose(dict, runName))
        If pick <> 0 Then Return False

        _closeWhenIdle = True
        _stopAskedAt = DateTime.Now
        ShellLog.Info("close: stop requested, the window closes when the run ends")
        StopRuns()
        ActiveShellWindow?.RefreshStatus()
        Return False
    End Function

    Private Function RunningName() As String
        If _jobRun.IsRunning AndAlso Not String.IsNullOrEmpty(_jobRun.ActiveJobLabel) Then
            Return _jobRun.ActiveJobLabel
        End If
        Return Localization.T("rail_job_command")
    End Function

    Private Function GoToRunningCommand(targetPageId As String) As KitCommand
        Return New KitCommand("go-running-page", Localization.T(targetPageId),
                              Function(ctx)
                                  If ctx?.Session IsNot Nothing Then
                                      ctx.Session.Navigate(targetPageId, Nothing)
                                  Else
                                      ActiveShellWindow?.Navigate(targetPageId, Nothing)
                                  End If
                                  Return Task.CompletedTask
                              End Function) With {.Glyph = "nav.go-to"}
    End Function

    Private Shared Function VerdictCaption(res As CliRunResult) As String
        If res Is Nothing OrElse String.IsNullOrEmpty(res.Verdict) Then Return ""
        Return Localization.T("shell_verdict_" & res.Verdict.ToLowerInvariant().Replace(" ", "_"))
    End Function

    Private Shared Function VerdictTone(res As CliRunResult) As Tone
        If res Is Nothing Then Return Tone.Neutral
        Select Case res.Verdict
            Case "Passed", "Done" : Return Tone.Ok
            Case "Failed" : Return Tone.Danger
            Case "Not proven", "Stopped" : Return Tone.Warning
            Case Else : Return Tone.Info
        End Select
    End Function

    Private Sub OnAnyRunStateChanged()
        ActiveShellWindow?.RefreshStatus()
        RaiseEvent StateChanged()
    End Sub

    Private Sub OnJobRunFinished(res As CliRunResult)
        If ActiveDupPreviewScan IsNot Nothing Then
            Dim scan = ActiveDupPreviewScan
            ActiveDupPreviewScan = Nothing
            If res IsNot Nothing AndAlso res.ExitCode = 0 AndAlso
               (String.Equals(res.Verdict, "Done", StringComparison.OrdinalIgnoreCase) OrElse
                String.Equals(res.Verdict, "Passed", StringComparison.OrdinalIgnoreCase)) AndAlso
               System.IO.File.Exists(scan.PlanPath) Then
                Dim plan = DuplicatePreviewPlan.LoadFromFile(scan.PlanPath)
                If plan IsNot Nothing Then
                    scan.Plan = plan
                    PendingDupPreview = scan
                    _jobRun.ClearVerdict()
                    RaiseEvent DupPreviewChanged()
                Else
                    scan.CleanupTempFiles()
                    RaiseEvent DupPreviewChanged()
                End If
            Else
                scan.CleanupTempFiles()
                RaiseEvent DupPreviewChanged()
            End If
        End If
        OnAnyRunFinished(res)
    End Sub

    Private Sub OnCommandRunFinished(res As CliRunResult)
        ClearCommandCredential()
        OnAnyRunFinished(res)
    End Sub

    Private Sub OnAnyRunFinished(res As CliRunResult)
        If Not _jobRun.IsRunning Then _busyNotice = ""
        ActiveShellWindow?.RefreshStatus()
        RaiseEvent StateChanged()
        RaiseEvent RunFinished()
        AppHost.ShellRunFinished()
        If _closeWhenIdle AndAlso Not AnyRunActive() Then
            _closeWhenIdle = False
            _dispatcher.BeginInvoke(Sub() ActiveShellWindow?.Close())
        End If
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        ClearCommandCredential()
        If PendingDupPreview IsNot Nothing Then
            PendingDupPreview.CleanupTempFiles()
            PendingDupPreview = Nothing
        End If
        If ActiveDupPreviewScan IsNot Nothing Then
            ActiveDupPreviewScan.CleanupTempFiles()
            ActiveDupPreviewScan = Nothing
        End If
        _jobRun.Dispose()
        _commandRun.Dispose()
    End Sub

End Class
