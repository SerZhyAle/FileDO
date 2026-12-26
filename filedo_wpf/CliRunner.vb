Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json
Imports System.Threading
Imports System.Threading.Tasks

' Pure .NET 10 process execution, CLI-EVENT-STREAM JSONL reader, Win32 kill-on-close Job Object,
' and CLI-EVENT-STREAM rule 17 token explanation layer for the WPF shell.

Public NotInheritable Class CliResultInfo
    Public Property Verdict As String = ""
    Public Property Numbers As Dictionary(Of String, Object) = New Dictionary(Of String, Object)(StringComparer.Ordinal)
    Public Property FilesLeft As List(Of String) = New List(Of String)()
    Public Property Reports As List(Of String) = New List(Of String)()
End Class

Public NotInheritable Class CliProgressInfo
    Public Property DoneItems As Long
    Public Property TotalItems As Long
    Public Property DoneBytes As Long
    Public Property TotalBytes As Long
    Public Property SpeedBps As Double
    Public Property SecondsLeft As Double?
    Public Property Message As String = ""

    Public Function Percent() As Integer
        If TotalBytes > 0 Then
            Return CInt(Math.Max(0, Math.Min(100, Math.Round(DoneBytes * 100.0 / TotalBytes))))
        End If
        If TotalItems > 0 Then
            Return CInt(Math.Max(0, Math.Min(100, Math.Round(DoneItems * 100.0 / TotalItems))))
        End If
        Return -1
    End Function
End Class

Public NotInheritable Class CliFindingInfo
    Public Property FindingType As String = ""
    Public Property Message As String = ""
    Public Property Details As Dictionary(Of String, Object)
End Class

Public NotInheritable Class CliRunResult
    Public Property ExitCode As Integer
    Public Property Verdict As String = ""
    Public Property Reason As String = ""
    Public Property Output As String = ""
    Public Property Duration As TimeSpan
    Public Property ResultInfo As CliResultInfo
    ' The whole `--json` answer line of the run, `data` included; empty without `--json`. The event
    ' stream carries no `data`, and Output shortens long lines, so it is kept apart (FILEDO-1327).
    Public Property AnswerLine As String = ""
    Public Property TimedOut As Boolean
    Public Property ErrorReason As String = ""
    Public Property ErrorDetails As Dictionary(Of String, Object)
    Public Property Findings As List(Of CliFindingInfo) = New List(Of CliFindingInfo)()
    Public Property ReportPath As String = ""
    Public Property DuplicatePlan As DuplicatePreviewPlan = Nothing
    Public Property CompareSummary As CompareReportSummary = Nothing
    Public Property FileFacts As FileFacts = Nothing
    Public Property Checkup As CheckupCard = Nothing
End Class

Public NotInheritable Class CliRunner
    Implements IDisposable

    Private Const ErrorCancelled As Integer = 1223
    Private Const OutputDrainMs As Integer = 3000
    Private Const OutputHeadChars As Integer = 64 * 1024
    Private Const OutputTailChars As Integer = 1024 * 1024
    Private Const KnownSchemaVersion As Integer = 1
    Private Const MaxCollectedFindings As Integer = 500

    Public Event OutputLineReceived(line As String, isError As Boolean)
    Public Event StepChanged(stepName As String, description As String)
    Public Event ProgressReported(progress As CliProgressInfo)
    Public Event FindingReported(findingType As String, message As String, details As Dictionary(Of String, Object))
    Public Event NoteReported(message As String)
    Public Event ResultReceived(result As CliResultInfo)

    Private currentProcess As Process
    Private currentStopFile As String = ""
    Private isRunning As Boolean = False
    Private ReadOnly outputLock As New Object()
    Private ReadOnly outputHead As New StringBuilder()
    Private ReadOnly outputTail As New Queue(Of String)()
    Private outputTailCharsCount As Long = 0
    Private outputDroppedLines As Long = 0
    Private spool As StreamWriter
    Private spoolBroken As Boolean = False
    Private latestResultInfo As CliResultInfo
    Private answerLine As String = ""
    Private firstErrorReason As String = ""
    Private firstErrorDetails As Dictionary(Of String, Object)
    Private collectedFindings As New List(Of CliFindingInfo)()
    Private channelRefusedVersion As Integer = 0
    Private runStepName As String = ""
    Private runPercent As Integer = -1
    Private lastReport As String = ""
    Private eventOffset As Long = 0
    Private disposed As Boolean = False

    ' False for a page's own reads: they leave no run report and so no History row (FILEDO-1328).
    Public Property KeepReport As Boolean = True
    ' False: the report names the run but holds none of its output, and the event file is removed.
    Public Property KeepOutput As Boolean = True

    Public ReadOnly Property IsActive As Boolean
        Get
            Return isRunning
        End Get
    End Property

    Public ReadOnly Property CurrentStep As String
        Get
            Return runStepName
        End Get
    End Property

    Public ReadOnly Property CurrentPercent As Integer
        Get
            Return runPercent
        End Get
    End Property

    Public ReadOnly Property LastReportPath As String
        Get
            Return lastReport
        End Get
    End Property

    Public Shared Function GetAppDataDir() As String
        Return ShellLog.GetAppDataDir()
    End Function

    Private Const RunFileRetentionDays As Integer = 7
    Private Const ReportRetentionDays As Integer = 30

    Public Shared Function GetRunsDir() As String
        Dim dir = Path.Combine(GetAppDataDir(), "runs")
        If Not Directory.Exists(dir) Then Directory.CreateDirectory(dir)
        Return dir
    End Function

    Public Shared Sub SweepOldRuns()
        Try
            SweepDirectory(GetRunsDir(), RunFileRetentionDays)
            SweepDirectory(ShellLog.GetReportsDir(), ReportRetentionDays)
        Catch ex As Exception
            ShellLog.Write("sweep old runs and reports", ex)
        End Try
    End Sub

    Friend Shared Function SweepDirectory(dir As String, days As Integer) As Integer
        Dim removed = 0
        Try
            If String.IsNullOrEmpty(dir) OrElse Not Directory.Exists(dir) Then Return 0
            Dim cutoff = DateTime.Now.AddDays(-days)
            For Each f In Directory.GetFiles(dir, "*.*")
                If File.GetLastWriteTime(f) < cutoff Then
                    Try
                        File.Delete(f)
                        removed += 1
                    Catch
                    End Try
                End If
            Next
        Catch ex As Exception
            ShellLog.Write("sweep " & dir, ex)
        End Try
        Return removed
    End Function

    Public Shared Function LocateCLI() As String
        Dim appDir = AppDomain.CurrentDomain.BaseDirectory
        Dim sibling = Path.Combine(appDir, "filedo.exe")
        If File.Exists(sibling) Then Return sibling

        If File.Exists("filedo.exe") Then Return Path.GetFullPath("filedo.exe")

        Dim devSibling = Path.GetFullPath(Path.Combine(appDir, "..", "..", "..", "dist", "bin", "filedo.exe"))
        If File.Exists(devSibling) Then Return devSibling

        Dim pathVar = Environment.GetEnvironmentVariable("PATH")
        If Not String.IsNullOrEmpty(pathVar) Then
            For Each pDir In pathVar.Split(Path.PathSeparator)
                Try
                    Dim cand = Path.Combine(pDir.Trim(), "filedo.exe")
                    If File.Exists(cand) Then Return cand
                Catch
                End Try
            Next
        End If
        Return "filedo.exe"
    End Function

    Public Shared Function NewStartInfo(fileName As String, arguments As String, workingDir As String, elevate As Boolean) As ProcessStartInfo
        Dim psi As New ProcessStartInfo() With {
            .FileName = fileName,
            .Arguments = arguments,
            .WorkingDirectory = workingDir,
            .UseShellExecute = False,
            .CreateNoWindow = True,
            .RedirectStandardOutput = True,
            .RedirectStandardError = True,
            .RedirectStandardInput = True,
            .StandardOutputEncoding = New UTF8Encoding(False),
            .StandardErrorEncoding = New UTF8Encoding(False)
        }
        If elevate Then
            psi.UseShellExecute = True
            psi.Verb = "runas"
            psi.RedirectStandardOutput = False
            psi.RedirectStandardError = False
            psi.RedirectStandardInput = False
            psi.StandardOutputEncoding = Nothing
            psi.StandardErrorEncoding = Nothing
        End If
        Return psi
    End Function

    Public Async Function ExecuteAsync(args As IEnumerable(Of String),
                                         Optional envVars As Dictionary(Of String, String) = Nothing,
                                         Optional stdinInput As String = Nothing,
                                         Optional elevate As Boolean = False) As Task(Of CliRunResult)
        If isRunning Then Throw New InvalidOperationException("A command is already running.")
        isRunning = True
        Dim startTime = DateTime.Now
        ResetOutputBuffer()
        latestResultInfo = Nothing
        firstErrorReason = ""
        firstErrorDetails = Nothing
        collectedFindings = New List(Of CliFindingInfo)()
        channelRefusedVersion = 0
        runStepName = ""
        runPercent = -1
        eventOffset = 0

        Dim runId = DateTime.Now.ToString("yyyyMMdd_HHmmss", CultureInfo.InvariantCulture) & "_" & Guid.NewGuid().ToString("N").Substring(0, 6)
        Dim fullArgs As New List(Of String)()
        Dim eventPath As String = ""
        Dim spoolPath As String = Nothing
        Dim psi As ProcessStartInfo = Nothing

        Try
            Dim runsDir = GetRunsDir()
            eventPath = Path.Combine(runsDir, runId & ".jsonl")
            currentStopFile = Path.Combine(runsDir, runId & ".stop")
            fullArgs.Add("--events")
            fullArgs.Add(eventPath)
            fullArgs.Add("--stop-file")
            fullArgs.Add(currentStopFile)
            If args IsNot Nothing Then fullArgs.AddRange(args)

            If KeepReport AndAlso ShellSettings.HistoryEnabled() AndAlso KeepOutput AndAlso Not IsSensitiveRun(fullArgs) Then
                spoolPath = Path.Combine(runsDir, runId & ".out")
                spool = New StreamWriter(spoolPath, False, New UTF8Encoding(False))
            End If

            psi = NewStartInfo(LocateCLI(), ArgQuoting.JoinArgs(fullArgs), GetAppDataDir(), elevate)
            If envVars IsNot Nothing AndAlso Not psi.UseShellExecute Then
                For Each kv In envVars
                    psi.EnvironmentVariables(kv.Key) = kv.Value
                Next
            End If
        Catch ex As Exception
            ShellLog.Write("prepare the run", ex)
            CloseSpool()
            DeleteQuietly(spoolPath)
            isRunning = False
            Return New CliRunResult With {
                .ExitCode = 2,
                .Verdict = "Not proven",
                .Reason = "shell_start_failed",
                .Output = "",
                .Duration = DateTime.Now - startTime
            }
        End Try

        Return Await Task.Run(
            Function() As CliRunResult
                Try
                    currentProcess = New Process With {.StartInfo = psi, .EnableRaisingEvents = True}
                    If Not psi.UseShellExecute Then
                        AddHandler currentProcess.OutputDataReceived, Sub(s, e) OnOutput(e.Data, False)
                        AddHandler currentProcess.ErrorDataReceived, Sub(s, e) OnOutput(e.Data, True)
                    End If
                    currentProcess.Start()
                    If Not psi.UseShellExecute Then
                        ChildJob.Assign(currentProcess)
                        currentProcess.BeginOutputReadLine()
                        currentProcess.BeginErrorReadLine()
                        FeedAndCloseStdin(currentProcess, stdinInput)
                    End If
                    While Not currentProcess.WaitForExit(100)
                        PollEvents(eventPath)
                    End While
                    DrainOutput(currentProcess)
                    PollEvents(eventPath)

                    Dim duration = DateTime.Now - startTime
                    Dim exitCode = currentProcess.ExitCode
                    Dim reason = ""
                    Dim verdict = Judge(exitCode, latestResultInfo, File.Exists(currentStopFile), channelRefusedVersion, reason)
                    CloseSpool()
                    SaveReport(runId, fullArgs, verdict, exitCode, duration, spoolPath)
                    ' A parser finding can quote the file.
                    If Not KeepOutput Then DeleteQuietly(eventPath)

                    Return New CliRunResult With {
                        .ExitCode = exitCode,
                        .Verdict = verdict,
                        .Reason = reason,
                        .Output = OutputText(),
                        .Duration = duration,
                        .ResultInfo = latestResultInfo,
                        .ErrorReason = firstErrorReason,
                        .ErrorDetails = firstErrorDetails,
                        .Findings = New List(Of CliFindingInfo)(collectedFindings),
                        .ReportPath = lastReport,
                        .AnswerLine = answerLine
                    }
                Catch ex As System.ComponentModel.Win32Exception When ex.NativeErrorCode = ErrorCancelled
                    Return New CliRunResult With {
                        .ExitCode = 2,
                        .Verdict = "Stopped",
                        .Reason = "shell_elevation_refused",
                        .Output = OutputText(),
                        .Duration = DateTime.Now - startTime
                    }
                Catch ex As Exception
                    ShellLog.Write("start or watch filedo.exe", ex)
                    Return New CliRunResult With {
                        .ExitCode = 2,
                        .Verdict = "Not proven",
                        .Reason = "shell_start_failed",
                        .Output = OutputText(),
                        .Duration = DateTime.Now - startTime
                    }
                Finally
                    CloseSpool()
                    DeleteQuietly(spoolPath)
                    DeleteQuietly(currentStopFile)
                    DeleteQuietly(eventPath)
                    If currentProcess IsNot Nothing Then
                        currentProcess.Dispose()
                        currentProcess = Nothing
                    End If
                    isRunning = False
                End Try
            End Function)
    End Function

    Public Sub RequestStop()
        If Not isRunning OrElse String.IsNullOrEmpty(currentStopFile) Then Return
        Try
            File.WriteAllText(currentStopFile, "stop")
        Catch ex As Exception
            ShellLog.Write("write the stop file", ex)
        End Try
    End Sub

    Public Sub ForceKill()
        If isRunning AndAlso currentProcess IsNot Nothing Then
            Try
                currentProcess.Kill()
            Catch ex As Exception
                ShellLog.Write("end filedo.exe", ex)
            End Try
        End If
    End Sub

    Public Shared Function Judge(exitCode As Integer, result As CliResultInfo, stopped As Boolean, refusedVersion As Integer, ByRef reason As String) As String
        reason = ""
        If refusedVersion > KnownSchemaVersion Then
            reason = "shell_channel_unsupported"
            Return "Not proven"
        End If
        If result Is Nothing OrElse String.IsNullOrEmpty(result.Verdict) Then
            If stopped Then Return "Stopped"
            reason = "shell_not_proven_reason"
            Return "Not proven"
        End If
        Dim verdict = result.Verdict
        If stopped AndAlso verdict <> "Stopped" AndAlso verdict <> "Failed" Then Return "Stopped"
        If verdict <> "Passed" AndAlso verdict <> "Done" AndAlso verdict <> "Failed" AndAlso
           verdict <> "Not proven" AndAlso verdict <> "Stopped" Then
            reason = "shell_verdict_unknown"
            Return "Not proven"
        End If
        Dim agrees As Boolean
        Select Case verdict
            Case "Passed", "Done" : agrees = (exitCode = 0)
            Case "Failed" : agrees = (exitCode = 1 OrElse exitCode = 20 OrElse exitCode = 21)
            Case "Not proven" : agrees = (exitCode = 2 OrElse (exitCode >= 10 AndAlso exitCode <= 15) OrElse (exitCode >= 22 AndAlso exitCode <= 24))
            Case "Stopped" : agrees = (exitCode = 0 OrElse exitCode = 16)
            Case Else
                reason = "shell_verdict_unknown"
                Return "Not proven"
        End Select
        If Not agrees Then
            reason = "shell_verdict_mismatch"
            Return "Not proven"
        End If
        Return verdict
    End Function

    Private Sub PollEvents(eventPath As String)
        If disposed OrElse channelRefusedVersion > KnownSchemaVersion OrElse String.IsNullOrEmpty(eventPath) OrElse Not File.Exists(eventPath) Then Return
        Dim buffer As Byte()
        Try
            Using fs As New FileStream(eventPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If fs.Length <= eventOffset Then Return
                Dim pending = CInt(Math.Min(Integer.MaxValue, fs.Length - eventOffset))
                buffer = New Byte(pending - 1) {}
                fs.Seek(eventOffset, SeekOrigin.Begin)
                Dim got = 0
                While got < buffer.Length
                    Dim n = fs.Read(buffer, got, buffer.Length - got)
                    If n <= 0 Then Exit While
                    got += n
                End While
                If got < buffer.Length Then ReDim Preserve buffer(Math.Max(0, got) - 1)
            End Using
        Catch
            Return
        End Try
        If buffer Is Nothing OrElse buffer.Length = 0 Then Return
        Dim lastNewline = Array.LastIndexOf(buffer, CByte(10))
        If lastNewline < 0 Then Return
        Dim complete = Encoding.UTF8.GetString(buffer, 0, lastNewline + 1)
        eventOffset += lastNewline + 1
        For Each line In complete.Split(New Char() {ChrW(10)})
            If channelRefusedVersion > KnownSchemaVersion Then Exit For
            Dim trimmed = line.TrimEnd(ChrW(13))
            If Not String.IsNullOrWhiteSpace(trimmed) Then ParseEventLine(trimmed)
        Next
    End Sub

    Private Sub ParseEventLine(line As String)
        Try
            Using doc = JsonDocument.Parse(line)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return
                Dim svEl As JsonElement
                Dim schemaVersion = KnownSchemaVersion
                If root.TryGetProperty("schemaVersion", svEl) Then
                    If svEl.ValueKind <> JsonValueKind.Number OrElse Not svEl.TryGetInt32(schemaVersion) Then
                        channelRefusedVersion = KnownSchemaVersion + 1
                        Return
                    End If
                    If schemaVersion > KnownSchemaVersion Then
                        channelRefusedVersion = schemaVersion
                        Return
                    End If
                End If
                Dim kind = JsonStr(root, "kind")
                Dim dataEl As JsonElement
                If Not root.TryGetProperty("data", dataEl) OrElse dataEl.ValueKind <> JsonValueKind.Object Then Return
                Select Case kind
                    Case "step"
                        Dim sName = JsonStr(dataEl, "name")
                        Dim sDesc = JsonStr(dataEl, "description")
                        runStepName = sName
                        RaiseEvent StepChanged(sName, sDesc)
                    Case "progress"
                        Dim p As New CliProgressInfo With {
                            .DoneItems = JsonLong(dataEl, "doneItems"),
                            .TotalItems = JsonLong(dataEl, "totalItems"),
                            .DoneBytes = JsonLong(dataEl, "doneBytes"),
                            .TotalBytes = JsonLong(dataEl, "totalBytes"),
                            .SpeedBps = JsonDouble(dataEl, "speedBps"),
                            .SecondsLeft = JsonNullableDouble(dataEl, "secondsLeft"),
                            .Message = JsonStr(dataEl, "message")
                        }
                        runPercent = p.Percent()
                        RaiseEvent ProgressReported(p)
                    Case "finding"
                        Dim fType = JsonStr(dataEl, "type")
                        Dim msg = JsonStr(dataEl, "message")
                        Dim details As Dictionary(Of String, Object) = Nothing
                        Dim detEl As JsonElement
                        If dataEl.TryGetProperty("details", detEl) AndAlso detEl.ValueKind = JsonValueKind.Object Then
                            details = ToObjectDictionary(detEl)
                        End If
                        If String.Equals(fType, "error", StringComparison.Ordinal) AndAlso String.IsNullOrEmpty(firstErrorReason) AndAlso details IsNot Nothing Then
                            Dim rawToken As Object = Nothing
                            If details.TryGetValue("reason", rawToken) AndAlso TypeOf rawToken Is String Then
                                Dim tok = DirectCast(rawToken, String)
                                If Not String.IsNullOrWhiteSpace(tok) Then
                                    firstErrorReason = tok
                                    firstErrorDetails = details
                                End If
                            End If
                        End If
                        If collectedFindings.Count < MaxCollectedFindings Then
                            collectedFindings.Add(New CliFindingInfo With {
                                .FindingType = fType,
                                .Message = msg,
                                .Details = details
                            })
                        End If
                        RaiseEvent FindingReported(fType, msg, details)
                    Case "note"
                        RaiseEvent NoteReported(JsonStr(dataEl, "message"))
                    Case "result"
                        Dim r As New CliResultInfo With {
                            .Verdict = JsonStr(dataEl, "verdict")
                        }
                        Dim numEl As JsonElement
                        If dataEl.TryGetProperty("numbers", numEl) AndAlso numEl.ValueKind = JsonValueKind.Object Then
                            r.Numbers = ToObjectDictionary(numEl)
                        End If
                        Dim flEl As JsonElement
                        If dataEl.TryGetProperty("filesLeft", flEl) AndAlso flEl.ValueKind = JsonValueKind.Array Then
                            For Each item In flEl.EnumerateArray()
                                If item.ValueKind = JsonValueKind.String Then r.FilesLeft.Add(item.GetString())
                            Next
                        End If
                        Dim repEl As JsonElement
                        If dataEl.TryGetProperty("reports", repEl) AndAlso repEl.ValueKind = JsonValueKind.Array Then
                            For Each item In repEl.EnumerateArray()
                                If item.ValueKind = JsonValueKind.String Then r.Reports.Add(item.GetString())
                            Next
                        End If
                        latestResultInfo = r
                        RaiseEvent ResultReceived(r)
                End Select
            End Using
        Catch ex As Exception
            ShellLog.Info("event line dropped: " & ex.GetType().Name & ", " & line.Length.ToString(CultureInfo.InvariantCulture) & " characters")
        End Try
    End Sub

    Private Shared Function JsonStr(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then
            Return If(el.GetString(), "")
        End If
        Return ""
    End Function

    Private Shared Function JsonLong(obj As JsonElement, name As String) As Long
        Dim el As JsonElement
        Dim v As Long = 0
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt64(v) Then Return v
        Return 0L
    End Function

    Private Shared Function JsonDouble(obj As JsonElement, name As String) As Double
        Dim el As JsonElement
        Dim v As Double = 0
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetDouble(v) Then Return v
        Return 0.0
    End Function

    Private Shared Function JsonNullableDouble(obj As JsonElement, name As String) As Double?
        Dim el As JsonElement
        Dim v As Double = 0
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetDouble(v) AndAlso
           Double.IsFinite(v) Then
            Return v
        End If
        Return Nothing
    End Function

    Private Shared Function ToObjectDictionary(obj As JsonElement) As Dictionary(Of String, Object)
        Dim dict As New Dictionary(Of String, Object)(StringComparer.Ordinal)
        For Each prop In obj.EnumerateObject()
            dict(prop.Name) = ToClrValue(prop.Value)
        Next
        Return dict
    End Function

    Private Shared Function ToClrValue(el As JsonElement) As Object
        Select Case el.ValueKind
            Case JsonValueKind.String : Return el.GetString()
            Case JsonValueKind.True : Return True
            Case JsonValueKind.False : Return False
            Case JsonValueKind.Number
                Dim l As Long
                If el.TryGetInt64(l) Then Return l
                Dim d As Double
                If el.TryGetDouble(d) Then Return d
                Return 0L
            Case JsonValueKind.Object : Return ToObjectDictionary(el)
            Case JsonValueKind.Array
                Dim list As New List(Of Object)()
                For Each item In el.EnumerateArray()
                    list.Add(ToClrValue(item))
                Next
                Return list
            Case Else
                Return Nothing
        End Select
    End Function

    Private Sub ResetOutputBuffer()
        SyncLock outputLock
            outputHead.Clear()
            outputTail.Clear()
            outputTailCharsCount = 0
            outputDroppedLines = 0
            answerLine = ""
            spoolBroken = False
        End SyncLock
    End Sub

    Private Sub OnOutput(line As String, isError As Boolean)
        If line Is Nothing Then Return
        SyncLock outputLock
            If Not isError AndAlso line.StartsWith("{""schemaVersion"":", StringComparison.Ordinal) Then answerLine = line
            Dim safeLine = If(line.Length > 16384, line.Substring(0, 16384) & " [..]", line)
            If outputTail.Count = 0 AndAlso outputHead.Length + safeLine.Length + 2 <= OutputHeadChars Then
                outputHead.AppendLine(safeLine)
            Else
                outputTail.Enqueue(safeLine)
                outputTailCharsCount += safeLine.Length + 2
                While outputTailCharsCount > OutputTailChars AndAlso outputTail.Count > 1
                    Dim gone = outputTail.Dequeue()
                    outputTailCharsCount -= gone.Length + 2
                    outputDroppedLines += 1
                End While
            End If
            If spool IsNot Nothing Then
                Try
                    spool.WriteLine(line)
                Catch ex As Exception
                    ShellLog.Write("spool the run's output", ex)
                    spoolBroken = True
                    Try
                        spool.Dispose()
                    Catch
                    End Try
                    spool = Nothing
                End Try
            End If
        End SyncLock
        RaiseEvent OutputLineReceived(line, isError)
    End Sub

    Private Function OutputText() As String
        SyncLock outputLock
            Dim sb As New StringBuilder()
            sb.Append(outputHead.ToString())
            If outputDroppedLines > 0 Then
                sb.AppendLine("[.. " & outputDroppedLines.ToString(CultureInfo.InvariantCulture) & " lines not kept here ..]")
            End If
            For Each line In outputTail
                sb.AppendLine(line)
            Next
            Return sb.ToString()
        End SyncLock
    End Function

    Private Sub CloseSpool()
        SyncLock outputLock
            If spool Is Nothing Then Return
            Try
                spool.Dispose()
            Catch ex As Exception
                ShellLog.Write("close the run's output spool", ex)
                spoolBroken = True
            End Try
            spool = Nothing
        End SyncLock
    End Sub

    Private Sub SaveReport(runId As String, args As IList(Of String), verdict As String, exitCode As Integer,
                           duration As TimeSpan, spoolPath As String)
        lastReport = ""
        If Not KeepReport OrElse Not ShellSettings.HistoryEnabled() Then Return
        Try
            Dim reportFile = Path.Combine(ShellLog.GetReportsDir(), "report_" & runId & ".log")
            Dim sensitive = IsSensitiveRun(args)
            Using w As New StreamWriter(reportFile, False, New UTF8Encoding(False))
                w.WriteLine("FileDO Run Report")
                w.WriteLine("Run ID: " & runId)
                w.WriteLine("Timestamp: " & DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture))
                w.WriteLine("Command: " & ArgQuoting.JoinArgs(RedactCommandArgs(args)))
                w.WriteLine("Verdict: " & verdict)
                w.WriteLine("Exit Code: " & exitCode.ToString(CultureInfo.InvariantCulture))
                w.WriteLine("Duration: " & duration.ToString("hh\:mm\:ss", CultureInfo.InvariantCulture))
                w.WriteLine(New String("-"c, 60))
                If Not KeepOutput Then
                    w.WriteLine("(The output of a file preview is not kept: it holds what is in the file.)")
                ElseIf sensitive Then
                    w.WriteLine("(The output of this run is not kept: it can name the file a container keeps sealed.)")
                ElseIf Not spoolBroken AndAlso Not String.IsNullOrEmpty(spoolPath) AndAlso File.Exists(spoolPath) Then
                    Using r As New StreamReader(spoolPath, New UTF8Encoding(False))
                        Dim line = r.ReadLine()
                        While line IsNot Nothing
                            w.WriteLine(line)
                            line = r.ReadLine()
                        End While
                    End Using
                Else
                    w.Write(OutputText())
                End If
            End Using
            lastReport = reportFile
            RunSidecar.RecordUndo(reportFile, RedactCommandArgs(args), DateTime.Now - duration)
        Catch ex As Exception
            ShellLog.Write("save the run report", ex)
        End Try
    End Sub

    Public Shared ReadOnly FdsecFamilyTokens As String() = {
        "secure", "sec", "unsecure", "uns", "unsec", "reveal", "rev", "fdsec", "fds"}
    Public Shared ReadOnly FdsecSubVerbs As String() = {"info", "verify", "register", "unregister"}
    Public Shared ReadOnly FdsecKeptWords As String() = {
        "del", "delete", "wipe", "rename", "ren", "here", "suite2", "start",
        "-rw", "rw", "-keep", "keep", "-y", "y", "--force", "force", "-all-users"}
    Public Shared ReadOnly VdRedactVerbs As String() = {
        "new", "create", "mount", "mnt", "attach", "unmount", "umount", "detach", "save", "seal",
        "info", "i", "pass", "export", "extract", "ext", "verify", "vfy", "compact", "shrink", "grow", "resize",
        "format", "chkdsk", "destroy", "erase", "clone", "add", "forget", "list", "ls", "auto", "guard", "status", "stop",
        "register", "unregister", "share", "autostart", "open", "close", "disks", "image", "adopt", "run", "autorepair"}
    Public Shared ReadOnly VdRedactKeeps As String() = {
        "plain", "fast", "ram", "vault", "sealed", "ro", "readonly", "noscan", "force", "-y", "y",
        "nosave", "off", "on", "logon", "short", "health", "-all-users", "nopass", "new", "raw", "vhd", "wipe",
        "fs", "ntfs", "exfat", "run", "noletter", "worker", "keep", "stdin", "consent", "part", "max", "fix", "nohist", "no_history", "norepair"}
    Public Shared ReadOnly VdRedactValueWords As String() = {"as", "label", "to", "wait", "size", "at"}
    Public Shared ReadOnly VdMountWords As String() = {"ro", "readonly", "noscan", "as", "noletter", "worker", "keep", "stdin", "nohist", "no_history", "norepair"}
    Public Shared ReadOnly VdSubjectless As String() = {"list", "ls", "status", "stop", "register", "unregister", "disks", "autorepair"}

    Private Shared Function IsOneOf(token As String, words As String()) As Boolean
        Return Array.IndexOf(words, token) >= 0
    End Function

    Public Shared Function IsCredentialToken(t As String) As Boolean
        If t Is Nothing OrElse Not t.StartsWith("p:", StringComparison.Ordinal) Then Return False
        Dim v = t.Substring(2)
        Return v = "" OrElse (v(0) <> "\"c AndAlso v(0) <> "/"c)
    End Function

    Private Shared Function ContainerSlotUnrecognised(slot As String, followed As Boolean) As Boolean
        If Not followed OrElse String.IsNullOrEmpty(slot) OrElse slot.IndexOfAny({"\"c, "/"c}) >= 0 OrElse
           slot.EndsWith(".fd-sec", StringComparison.OrdinalIgnoreCase) Then Return False
        Try
            Dim seen = TargetPath.AsChildSeesIt(slot)
            Return Not (File.Exists(seen) OrElse Directory.Exists(seen))
        Catch
            Return True
        End Try
    End Function

    Private Shared Function IsCredentialPrefix(t As String) As Boolean
        Return t.StartsWith("p:", StringComparison.Ordinal) OrElse t.StartsWith("pf:", StringComparison.Ordinal) OrElse
               t.StartsWith("pe:", StringComparison.Ordinal) OrElse t.StartsWith("k:", StringComparison.Ordinal)
    End Function

    Private Shared Function VdSizeShaped(t As String) As Boolean
        Dim i = 0, dots = 0
        While i < t.Length AndAlso ((t(i) >= "0"c AndAlso t(i) <= "9"c) OrElse t(i) = "."c)
            If t(i) = "."c Then dots += 1
            i += 1
        End While
        If i = 0 OrElse dots > 1 OrElse i = dots Then Return False
        Dim rest = t.Substring(i).ToLowerInvariant()
        Return IsOneOf(rest, {"", "k", "m", "g", "t", "kb", "mb", "gb", "tb"})
    End Function

    Private Shared Function VdContainerLike(t As String) As Boolean
        Dim ext = ""
        For i = t.Length - 1 To 0 Step -1
            If t(i) = "\"c OrElse t(i) = "/"c Then Exit For
            If t(i) = "."c Then
                ext = t.Substring(i).ToLowerInvariant()
                Exit For
            End If
        Next
        Return ext = ".fdd" OrElse ext = ".vhd" OrElse ext = ".vhdx" OrElse ext = ".iso"
    End Function

    Private Shared Function VdDriveSpelling(t As String) As Boolean
        If t.Length < 2 OrElse t.Length > 3 OrElse t(1) <> ":"c Then Return False
        Dim c = Char.ToLowerInvariant(t(0))
        Return c >= "a"c AndAlso c <= "z"c AndAlso (t.Length = 2 OrElse t(2) = "\"c OrElse t(2) = "/"c)
    End Function

    Private Shared Function VdMountWord(t As String) As Boolean
        Dim lt = t.ToLowerInvariant()
        Return IsOneOf(lt, VdMountWords) OrElse VdDriveSpelling(t)
    End Function

    Private Shared Function VdLocate(out As List(Of String), ByRef target As Integer) As Integer
        For i = 0 To out.Count - 2
            Dim lt = out(i).ToLowerInvariant()
            If lt = "vd" OrElse lt = "vdisk" Then
                target = i + 2
                Return i + 1
            End If
            If VdContainerLike(out(i)) AndAlso IsOneOf(out(i + 1).ToLowerInvariant(), VdRedactVerbs) Then
                target = i
                Return i + 1
            End If
        Next
        target = -1
        Return -1
    End Function

    Private Shared Sub RedactVdArgs(out As List(Of String), verbAt As Integer, target As Integer)
        Dim verb = out(verbAt).ToLowerInvariant()
        Dim start = verbAt + 1
        If Not IsOneOf(verb, VdRedactVerbs) Then target = -1
        If IsOneOf(verb, VdSubjectless) Then target = -1
        If target > verbAt AndAlso target < out.Count Then
            If IsCredentialToken(out(target)) Then
                target = verbAt
            Else
                start = target + 1
            End If
        End If
        If (verb = "new" OrElse verb = "create") AndAlso target > verbAt Then
            start = target + 2
            Dim s = target + 1
            If s < out.Count AndAlso Not VdSizeShaped(out(s)) Then out(s) = "***"
        End If
        If (verb = "mount" OrElse verb = "mnt" OrElse verb = "attach") AndAlso start = out.Count - 1 Then
            Dim t = out(start)
            If Not IsCredentialPrefix(t) AndAlso Not VdMountWord(t) Then
                out(start) = "***"
                Return
            End If
        End If
        Dim destFree = (verb = "export" OrElse verb = "extract" OrElse verb = "ext")
        Dim sizeFree = (verb = "grow" OrElse verb = "resize")
        Dim keepNext = False
        For i = start To out.Count - 1
            Dim t = out(i)
            Dim lt = t.ToLowerInvariant()
            If keepNext Then
                keepNext = False
                Continue For
            End If
            If destFree AndAlso Not IsCredentialPrefix(t) AndAlso Not IsOneOf(lt, VdRedactKeeps) AndAlso Not IsOneOf(lt, VdRedactValueWords) Then
                destFree = False
            ElseIf t.StartsWith("p:", StringComparison.Ordinal) Then
                out(i) = "p:***"
            ElseIf t.StartsWith("pf:", StringComparison.Ordinal) OrElse t.StartsWith("pe:", StringComparison.Ordinal) OrElse
                   t.StartsWith("k:", StringComparison.Ordinal) Then
            ElseIf IsOneOf(lt, VdRedactValueWords) Then
                keepNext = True
                If lt = "to" Then destFree = False
            ElseIf IsOneOf(lt, VdRedactKeeps) OrElse VdContainerLike(t) OrElse VdDriveSpelling(t) Then
            ElseIf sizeFree AndAlso VdSizeShaped(t) Then
                sizeFree = False
            ElseIf verb = "autorepair" AndAlso (lt = "mount" OrElse lt = "sight" OrElse lt = "status") Then
            ElseIf verb = "status" AndAlso lt = "json" Then
            Else
                out(i) = "***"
            End If
        Next
    End Sub

    ' What `query past --text` looks for may be a secret; the twin of redactQueryPastText in cmd/filedo.
    Private Shared Sub RedactQueryPastText(out As List(Of String))
        Dim query = False, past = False
        Dim i = 0
        While i < out.Count
            Dim lt = out(i).ToLowerInvariant()
            If past AndAlso lt = "--text" AndAlso i + 1 < out.Count Then
                i += 1
                out(i) = "***"
            ElseIf past AndAlso lt.StartsWith("--text=", StringComparison.Ordinal) Then
                out(i) = out(i).Substring(0, "--text=".Length) & "***"
            ElseIf query AndAlso lt = "past" Then
                past = True
            ElseIf lt = "query" Then
                query = True
            End If
            i += 1
        End While
    End Sub

    Private Shared ReadOnly SensitiveHeaderSubstrings As String() = {
        "auth", "cookie", "token", "secret", "password", "passwd",
        "api-key", "apikey", "credential", "session", "signature",
        "x-amz-security", "bearer", "private-key"
    }

    Private Shared Function IsSensitiveHeader(name As String, value As String) As Boolean
        Dim lower = If(name, "").Trim().ToLowerInvariant()
        If lower.Length = 0 Then Return True
        If lower = "key" OrElse lower.EndsWith("-key", StringComparison.Ordinal) OrElse lower.EndsWith("_key", StringComparison.Ordinal) Then
            Return True
        End If
        For Each s In SensitiveHeaderSubstrings
            If lower.Contains(s) Then Return True
        Next
        Dim lv = If(value, "").Trim().ToLowerInvariant()
        Return lv.StartsWith("bearer ", StringComparison.Ordinal) OrElse
               lv.StartsWith("basic ", StringComparison.Ordinal) OrElse
               lv.StartsWith("token ", StringComparison.Ordinal) OrElse
               lv.StartsWith("digest ", StringComparison.Ordinal)
    End Function

    Private Shared Function RedactFetchHeaderValue(raw As String) As String
        Dim colon = If(raw, "").IndexOf(":"c)
        If colon <= 0 Then Return "***"
        Dim name = raw.Substring(0, colon)
        Dim val = raw.Substring(colon + 1)
        If IsSensitiveHeader(name, val) Then
            Return name.TrimEnd(" "c, ChrW(9)) & ": ***"
        End If
        Return raw
    End Function

    ' Sensitive header values passed to `fetch --header` are masked; the twin of redactFetchHeaders in cmd/filedo.
    Private Shared Sub RedactFetchHeaders(out As List(Of String))
        Dim seenFetch = False
        Dim i = 0
        While i < out.Count
            Dim t = out(i)
            Dim lt = t.ToLowerInvariant()
            If Not seenFetch Then
                If lt = "fetch" Then seenFetch = True
            ElseIf t = "--" Then
                Return
            ElseIf lt = "--header" AndAlso i + 1 < out.Count Then
                i += 1
                out(i) = RedactFetchHeaderValue(out(i))
            ElseIf lt.StartsWith("--header=", StringComparison.Ordinal) Then
                out(i) = t.Substring(0, "--header=".Length) & RedactFetchHeaderValue(t.Substring("--header=".Length))
            End If
            i += 1
        End While
    End Sub

    Public Shared Function RedactCommandArgs(args As IList(Of String)) As List(Of String)
        Dim out As New List(Of String)()
        If args Is Nothing Then Return out
        For Each a In args
            out.Add(If(a, ""))
        Next

        For i = 0 To out.Count - 1
            If IsCredentialToken(out(i)) Then out(i) = "p:***"
        Next
        RedactQueryPastText(out)
        RedactFetchHeaders(out)

        Dim verbAt = -1
        For i = 0 To out.Count - 1
            If IsOneOf(out(i).ToLowerInvariant(), FdsecFamilyTokens) Then
                verbAt = i
                Exit For
            End If
        Next

        Dim vdTarget = -1
        Dim vdVerb = VdLocate(out, vdTarget)
        If vdVerb >= 0 AndAlso (verbAt < 0 OrElse vdVerb <= verbAt) Then
            RedactVdArgs(out, vdVerb, vdTarget)
            Return out
        End If
        If verbAt < 0 Then Return out

        Dim start = verbAt + 1
        Dim fam = out(verbAt).ToLowerInvariant()
        If (fam = "fdsec" OrElse fam = "fds") AndAlso start < out.Count AndAlso IsOneOf(out(start).ToLowerInvariant(), FdsecSubVerbs) Then
            Dim sub_ = out(start).ToLowerInvariant()
            start += 1
            If (sub_ = "info" OrElse sub_ = "verify") AndAlso start < out.Count Then
                If Not IsCredentialToken(out(start)) AndAlso ContainerSlotUnrecognised(out(start), start + 1 < out.Count) Then out(start) = "***"
                start += 1
            End If
        End If

        Dim keepNext = False
        For i = start To out.Count - 1
            Dim t = out(i)
            Dim lt = t.ToLowerInvariant()
            If keepNext Then
                keepNext = False
                Continue For
            End If
            If lt = "to" Then
                keepNext = True
            ElseIf t.StartsWith("p:", StringComparison.Ordinal) Then
                out(i) = "p:***"
            ElseIf t.StartsWith("pf:", StringComparison.Ordinal) OrElse t.StartsWith("pe:", StringComparison.Ordinal) OrElse
                   t.StartsWith("k:", StringComparison.Ordinal) Then
            ElseIf IsOneOf(lt, FdsecKeptWords) Then
            Else
                out(i) = "***"
            End If
        Next
        Return out
    End Function

    Friend Sub PollEventsForTest(eventPath As String)
        PollEvents(eventPath)
    End Sub

    Friend Shared Function IsSensitiveRunForTest(args As IList(Of String)) As Boolean
        Return IsSensitiveRun(args)
    End Function

    Friend Shared Function IsSensitiveRun(args As IList(Of String)) As Boolean
        If args Is Nothing Then Return False
        For Each a In args
            Dim t = If(a, "").ToLowerInvariant()
            If t = "reveal" OrElse t = "rev" Then Return True
        Next
        Return False
    End Function

    Private Shared Sub FeedAndCloseStdin(p As Process, input As String)
        Try
            Using writer = p.StandardInput
                If input IsNot Nothing Then writer.Write(input)
            End Using
        Catch
        End Try
    End Sub

    Private Shared Sub DrainOutput(p As Process)
        If p Is Nothing Then Return
        Try
            Task.Run(Sub()
                         Try
                             p.WaitForExit()
                         Catch
                         End Try
                     End Sub).Wait(OutputDrainMs)
        Catch
        End Try
    End Sub

    Private Shared Sub DeleteQuietly(path As String)
        If String.IsNullOrEmpty(path) Then Return
        Try
            If File.Exists(path) Then File.Delete(path)
        Catch
        End Try
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If disposed Then Return
        disposed = True
        CloseSpool()
    End Sub

End Class

Public Module ChildJob

    Private Const JobObjectExtendedLimitInformation As Integer = 9
    Private Const JobObjectLimitSilentBreakawayOk As UInteger = &H1000UI
    Private Const JobObjectLimitKillOnJobClose As UInteger = &H2000UI

    <StructLayout(LayoutKind.Sequential)>
    Private Structure JOBOBJECT_BASIC_LIMIT_INFORMATION
        Public PerProcessUserTimeLimit As Long
        Public PerJobUserTimeLimit As Long
        Public LimitFlags As UInteger
        Public MinimumWorkingSetSize As UIntPtr
        Public MaximumWorkingSetSize As UIntPtr
        Public ActiveProcessLimit As UInteger
        Public Affinity As UIntPtr
        Public PriorityClass As UInteger
        Public SchedulingClass As UInteger
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure IO_COUNTERS
        Public ReadOperationCount As ULong
        Public WriteOperationCount As ULong
        Public OtherOperationCount As ULong
        Public ReadTransferCount As ULong
        Public WriteTransferCount As ULong
        Public OtherTransferCount As ULong
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure JOBOBJECT_EXTENDED_LIMIT_INFORMATION
        Public BasicLimitInformation As JOBOBJECT_BASIC_LIMIT_INFORMATION
        Public IoInfo As IO_COUNTERS
        Public ProcessMemoryLimit As UIntPtr
        Public JobMemoryLimit As UIntPtr
        Public PeakProcessMemoryUsed As UIntPtr
        Public PeakJobMemoryUsed As UIntPtr
    End Structure

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function CreateJobObject(attributes As IntPtr, name As String) As IntPtr
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function SetInformationJobObject(job As IntPtr, infoClass As Integer,
                                             ByRef info As JOBOBJECT_EXTENDED_LIMIT_INFORMATION, size As UInteger) As Boolean
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function AssignProcessToJobObject(job As IntPtr, process As IntPtr) As Boolean
    End Function

    Private ReadOnly gate As New Object()
    Private jobHandle As IntPtr = IntPtr.Zero
    Private creationFailed As Boolean = False

    Private Function EnsureJob() As IntPtr
        SyncLock gate
            If jobHandle <> IntPtr.Zero OrElse creationFailed Then Return jobHandle
            Try
                Dim h = CreateJobObject(IntPtr.Zero, Nothing)
                If h = IntPtr.Zero Then
                    creationFailed = True
                    Return IntPtr.Zero
                End If
                Dim info As New JOBOBJECT_EXTENDED_LIMIT_INFORMATION()
                info.BasicLimitInformation.LimitFlags = JobObjectLimitKillOnJobClose Or JobObjectLimitSilentBreakawayOk
                If Not SetInformationJobObject(h, JobObjectExtendedLimitInformation, info,
                                               CUInt(Marshal.SizeOf(GetType(JOBOBJECT_EXTENDED_LIMIT_INFORMATION)))) Then
                    creationFailed = True
                    Return IntPtr.Zero
                End If
                jobHandle = h
            Catch ex As Exception
                creationFailed = True
                ShellLog.Write("create the job object", ex)
            End Try
            Return jobHandle
        End SyncLock
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function IsProcessInJob(process As IntPtr, job As IntPtr, ByRef result As Boolean) As Boolean
    End Function

    ' True when the process is in this program's kill-on-close group (the self-test reads it, FILEDO-0422).
    Public Function Holds(p As Process) As Boolean
        Try
            Dim h = EnsureJob()
            If h = IntPtr.Zero OrElse p Is Nothing OrElse p.HasExited Then Return False
            Dim inside As Boolean
            Return IsProcessInJob(p.Handle, h, inside) AndAlso inside
        Catch
            Return False
        End Try
    End Function

    Public Sub Assign(p As Process)
        Try
            Dim h = EnsureJob()
            If h = IntPtr.Zero OrElse p Is Nothing OrElse p.HasExited Then Return
            AssignProcessToJobObject(h, p.Handle)
        Catch ex As Exception
            ShellLog.Write("put filedo.exe in the job object", ex)
        End Try
    End Sub

End Module

Public Module DiskErrorExplainer

    Private ReadOnly RefusedCharacters As String = """ < > " & ChrW(&H7C)

    Private Const OneKiB As Double = 1024.0
    Private Const OneMiB As Double = 1024.0 * 1024.0
    Private Const OneGiB As Double = 1024.0 * 1024.0 * 1024.0

    Public Function TokenSentence(token As String, details As Dictionary(Of String, Object),
                                  dict As Dictionary(Of String, String), culture As CultureInfo) As String
        Select Case token
            Case "destination-name"
                Return Localization.Format(Word(dict, "shell_fdsec_dest_name"), RefusedCharacters)
            Case "fill-insufficient-space"
                Dim fileBytes, freeBytes, reserveBytes As Long
                If Not TryBytes(details, "fileBytes", fileBytes) OrElse Not TryBytes(details, "freeBytes", freeBytes) OrElse
                   Not TryBytes(details, "reserveBytes", reserveBytes) Then Return ""
                Return Localization.Format(Word(dict, "shell_why_fill_space"),
                                           SizeText(fileBytes, dict, culture), SizeText(freeBytes, dict, culture),
                                           SizeText(reserveBytes, dict, culture))
            Case "test-insufficient-space"
                Dim requiredBytes, availableBytes As Long
                If Not TryBytes(details, "requiredBytes", requiredBytes) OrElse
                   Not TryBytes(details, "availableBytes", availableBytes) Then Return ""
                Return Localization.Format(Word(dict, "shell_why_test_space"),
                                           SizeText(requiredBytes, dict, culture), SizeText(availableBytes, dict, culture))
            Case "container-insufficient-space"
                Dim freeBytes, neededBytes As Long
                If Not TryBytes(details, "freeBytes", freeBytes) OrElse Not TryBytes(details, "neededBytes", neededBytes) Then Return ""
                Return Localization.Format(Word(dict, "shell_why_container_space"),
                                           SizeText(freeBytes, dict, culture), SizeText(neededBytes, dict, culture))
            Case "volume-full"
                Return Word(dict, "shell_why_volume_full")
            Case "file-in-use"
                Return Word(dict, "shell_why_file_in_use")
        End Select
        Return ""
    End Function

    Private Function Word(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return Localization.T(key)
    End Function

    Private Function SizeText(bytes As Long, dict As Dictionary(Of String, String), culture As CultureInfo) As String
        Dim size = CDbl(Math.Max(bytes, 0L))
        Dim unitKey As String
        If size >= OneGiB Then
            size /= OneGiB
            unitKey = "shell_size_gb"
        ElseIf size >= OneMiB Then
            size /= OneMiB
            unitKey = "shell_size_mb"
        Else
            size /= OneKiB
            unitKey = "shell_size_kb"
        End If
        Return size.ToString("0.##", culture) & " " & Word(dict, unitKey)
    End Function

    Private Function TryBytes(details As Dictionary(Of String, Object), key As String, ByRef value As Long) As Boolean
        value = 0
        If details Is Nothing Then Return False
        Dim raw As Object = Nothing
        If Not details.TryGetValue(key, raw) OrElse raw Is Nothing Then Return False
        Try
            If TypeOf raw Is Long Then
                value = DirectCast(raw, Long)
                Return value >= 0
            End If
            If TypeOf raw Is Integer Then
                value = DirectCast(raw, Integer)
                Return value >= 0
            End If
            If TypeOf raw Is Double Then
                Dim d = DirectCast(raw, Double)
                If Double.IsNaN(d) OrElse Double.IsInfinity(d) OrElse d < 0 OrElse d <> Math.Floor(d) OrElse d > 9.0E+18 Then Return False
                value = Convert.ToInt64(d, CultureInfo.InvariantCulture)
                Return True
            End If
        Catch
        End Try
        Return False
    End Function

End Module

Public Module RunExplanation

    Public Const DestinationName As String = "destination-name"
    Public Const FillInsufficientSpace As String = "fill-insufficient-space"
    Public Const TestInsufficientSpace As String = "test-insufficient-space"
    Public Const ContainerInsufficientSpace As String = "container-insufficient-space"
    Public Const VolumeFull As String = "volume-full"
    Public Const FileInUse As String = "file-in-use"
    Public Const GenericKey As String = "shell_why_generic"
    Public Const CopyKeptKey As String = "shell_why_copy_kept"
    Public Const CopyKeptWithCopiedKey As String = "shell_why_copy_kept_with_copied"

    Public ReadOnly TableKeys As String() = {
        GenericKey, CopyKeptKey, CopyKeptWithCopiedKey,
        "shell_why_fill_space", "shell_why_test_space", "shell_why_container_space",
        "shell_why_volume_full", "shell_why_file_in_use",
        "shell_size_kb", "shell_size_mb", "shell_size_gb"}

    Private ReadOnly CopyZeroRequiredKeys As String() = {
        "failedFiles", "uncheckedFiles", "damagedSkippedFiles", "nameCollisions", "notRegularFiles"}

    Private ReadOnly CopyZeroOptionalKeys As String() = {
        "verifyFailedFiles", "itemsMissing", "itemsRefused", "itemsFailed", "folderDatesFailed"}

    Public Function SentenceFor(res As CliRunResult) As String
        Return SentenceFor(res, Localization.ForShell(), ShellCulture())
    End Function

    Public Function SentenceFor(res As CliRunResult, dict As Dictionary(Of String, String), culture As CultureInfo) As String
        If res Is Nothing OrElse Not String.Equals(res.Verdict, "Not proven", StringComparison.Ordinal) OrElse
           Not String.IsNullOrEmpty(res.Reason) Then Return ""
        Dim sentence = DiskErrorExplainer.TokenSentence(res.ErrorReason, res.ErrorDetails, dict, culture)
        If sentence <> "" Then Return sentence
        Dim copyKept = CopyKeptOnlySentence(res, dict)
        If copyKept <> "" Then Return copyKept
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(GenericKey, v) Then Return Localization.Multiline(v)
        Return GenericKey
    End Function

    Private Function CopyKeptOnlySentence(res As CliRunResult, dict As Dictionary(Of String, String)) As String
        If res Is Nothing OrElse res.ExitCode <> 2 OrElse Not String.IsNullOrEmpty(res.ErrorReason) Then Return ""
        If res.ResultInfo Is Nothing OrElse res.ResultInfo.Numbers Is Nothing Then Return ""
        ' A run cut short by --max-duration has clean counters too, but did not finish.
        If res.Output IsNot Nothing AndAlso res.Output.Contains("stopped at the --max-duration limit", StringComparison.Ordinal) Then Return ""
        Dim nums = res.ResultInfo.Numbers

        Dim keptFiles, copiedFiles, alreadyThereFiles As Long
        If Not TryWholeCount(nums, "keptFiles", keptFiles) OrElse keptFiles <= 0L Then Return ""
        If Not TryWholeCount(nums, "copiedFiles", copiedFiles) Then Return ""
        If Not TryWholeCount(nums, "alreadyThereFiles", alreadyThereFiles) Then Return ""

        For Each k In CopyZeroRequiredKeys
            Dim n As Long
            If Not TryWholeCount(nums, k, n) OrElse n <> 0L Then Return ""
        Next
        For Each k In CopyZeroOptionalKeys
            If nums.ContainsKey(k) Then
                Dim n As Long
                If Not TryWholeCount(nums, k, n) OrElse n <> 0L Then Return ""
            End If
        Next

        Dim key = If(copiedFiles > 0L, CopyKeptWithCopiedKey, CopyKeptKey)
        Dim tmpl As String = Nothing
        If dict Is Nothing OrElse Not dict.TryGetValue(key, tmpl) OrElse String.IsNullOrWhiteSpace(tmpl) Then Return ""
        Dim keptText = keptFiles.ToString(CultureInfo.InvariantCulture)
        Dim alreadyText = alreadyThereFiles.ToString(CultureInfo.InvariantCulture)
        If copiedFiles > 0L Then
            Dim copiedText = copiedFiles.ToString(CultureInfo.InvariantCulture)
            Return Localization.Format(Localization.Multiline(tmpl), keptText, copiedText, alreadyText)
        End If
        Return Localization.Format(Localization.Multiline(tmpl), keptText, alreadyText)
    End Function

    Private Function TryWholeCount(nums As Dictionary(Of String, Object), key As String, ByRef value As Long) As Boolean
        value = 0L
        Dim raw As Object = Nothing
        If Not nums.TryGetValue(key, raw) OrElse raw Is Nothing Then Return False
        Try
            If TypeOf raw Is Long Then
                value = DirectCast(raw, Long)
                Return value >= 0L
            End If
            If TypeOf raw Is Integer Then
                value = CLng(DirectCast(raw, Integer))
                Return value >= 0L
            End If
            If TypeOf raw Is Short Then
                value = CLng(DirectCast(raw, Short))
                Return value >= 0L
            End If
            If TypeOf raw Is Byte Then
                value = CLng(DirectCast(raw, Byte))
                Return True
            End If
            If TypeOf raw Is Double Then
                Dim d = DirectCast(raw, Double)
                If Double.IsNaN(d) OrElse Double.IsInfinity(d) OrElse d < 0.0 OrElse d <> Math.Floor(d) OrElse d > 9.0E+18 Then Return False
                value = Convert.ToInt64(d, CultureInfo.InvariantCulture)
                Return True
            End If
        Catch
        End Try
        Return False
    End Function

    Private Function ShellCulture() As CultureInfo
        Try
            Return CultureInfo.GetCultureInfo(ShellSettings.Language())
        Catch ex As CultureNotFoundException
            Return CultureInfo.InvariantCulture
        End Try
    End Function

End Module

Public Module WpfUiHelpers

    Public Function FormatDuration(d As TimeSpan) As String
        If d < TimeSpan.Zero Then d = TimeSpan.Zero
        Dim hours = CLng(Math.Floor(d.TotalHours))
        If hours >= 1 Then
            Return hours.ToString(CultureInfo.InvariantCulture) & ":" & d.ToString("mm\:ss", CultureInfo.InvariantCulture)
        End If
        Return d.ToString("mm\:ss", CultureInfo.InvariantCulture)
    End Function

    ' FILEDO-0605: linear time-left estimate from the elapsed share of work.
    ' Nothing when no percent base exists yet (unknown or finished total).
    Public Function EstimateRemaining(elapsed As TimeSpan, percent As Integer) As TimeSpan?
        If percent <= 0 OrElse percent >= 100 Then Return Nothing
        If elapsed <= TimeSpan.Zero Then Return Nothing
        Dim leftSeconds = elapsed.TotalSeconds * (100 - percent) / percent
        If Double.IsNaN(leftSeconds) OrElse Double.IsInfinity(leftSeconds) OrElse leftSeconds < 0 Then Return Nothing
        Return TimeSpan.FromSeconds(leftSeconds)
    End Function

    ' FILEDO-0865: prefer CLI secondsLeft (CLI-EVENT-STREAM rule 19) when >= 0,
    ' else estimate from byte ratio (before integer percent reaches 1%), else percent.
    Public Function EstimateRemaining(progress As CliProgressInfo, elapsed As TimeSpan) As TimeSpan?
        If progress IsNot Nothing AndAlso progress.SecondsLeft.HasValue Then
            Dim s = progress.SecondsLeft.Value
            If Double.IsFinite(s) AndAlso s >= 0 AndAlso s <= TimeSpan.MaxValue.TotalSeconds / 2.0 Then
                Return TimeSpan.FromSeconds(s)
            End If
        End If
        If progress IsNot Nothing AndAlso elapsed > TimeSpan.Zero AndAlso
           progress.TotalBytes > 0 AndAlso progress.DoneBytes > 0 AndAlso progress.DoneBytes < progress.TotalBytes Then
            Dim leftSeconds = elapsed.TotalSeconds * CDbl(progress.TotalBytes - progress.DoneBytes) / CDbl(progress.DoneBytes)
            If Double.IsFinite(leftSeconds) AndAlso leftSeconds >= 0 AndAlso leftSeconds <= TimeSpan.MaxValue.TotalSeconds / 2.0 Then
                Return TimeSpan.FromSeconds(leftSeconds)
            End If
        End If
        If progress Is Nothing Then Return Nothing
        Return EstimateRemaining(elapsed, progress.Percent())
    End Function

    Public Function IsWholeNumber(text As String) As Boolean
        Dim n As Long
        Return Long.TryParse(text, NumberStyles.None, CultureInfo.InvariantCulture, n)
    End Function

    Public Function IsDecimalNumber(text As String) As Boolean
        Dim d As Double
        Return Double.TryParse(text, NumberStyles.AllowDecimalPoint, CultureInfo.InvariantCulture, d)
    End Function

    Public Function CopyText(ownerHandle As IntPtr, text As String) As Boolean
        Try
            System.Windows.Clipboard.SetText(If(text, ""))
            Return True
        Catch ex As Exception
            ShellLog.Write("copy text to clipboard", ex)
            WpfShellDialogs.Problem(ownerHandle, Localization.Format(Localization.T("shell_copy_failed"), Problems.Cause(ex)), offerLogs:=True)
            Return False
        End Try
    End Function

    Public Sub OpenFolder(ownerHandle As IntPtr, folder As String)
        Try
            Process.Start(New ProcessStartInfo("explorer.exe", """" & folder & """") With {.UseShellExecute = False})
        Catch ex As Exception
            ShellLog.Write("open folder " & folder, ex)
            If WpfShellDialogs.Problem(ownerHandle,
                                       Localization.Format(Localization.T("shell_folder_open_failed"), folder, Problems.Cause(ex)),
                                       Localization.T("shell_btn_copy_path"),
                                       offerLogs:=True,
                                       actionGlyph:="action.copy") Then
                CopyText(ownerHandle, folder)
            End If
        End Try
    End Sub

    Public Sub OpenTextFile(ownerHandle As IntPtr, filePath As String)
        If String.IsNullOrWhiteSpace(filePath) Then Return
        Try
            Dim ext = Path.GetExtension(filePath)
            If String.Equals(ext, ".lst", StringComparison.OrdinalIgnoreCase) Then
                Process.Start(New ProcessStartInfo("notepad.exe", """" & filePath & """") With {.UseShellExecute = False})
                Return
            End If
            Try
                Process.Start(New ProcessStartInfo(filePath) With {.UseShellExecute = True})
            Catch w32 As System.ComponentModel.Win32Exception When w32.NativeErrorCode = 1155
                Process.Start(New ProcessStartInfo("notepad.exe", """" & filePath & """") With {.UseShellExecute = False})
            End Try
        Catch ex As Exception
            ShellLog.Write("open text file " & filePath, ex)
            If WpfShellDialogs.Problem(ownerHandle,
                                       Localization.Format(Localization.T("shell_file_open_failed"), filePath, Problems.Cause(ex)),
                                       Localization.T("shell_btn_copy_path"),
                                       offerLogs:=True,
                                       actionGlyph:="action.copy") Then
                CopyText(ownerHandle, filePath)
            End If
        End Try
    End Sub

    Public Sub RevealFile(ownerHandle As IntPtr, filePath As String)
        If String.IsNullOrWhiteSpace(filePath) Then Return
        Try
            If File.Exists(filePath) Then
                Process.Start(New ProcessStartInfo("explorer.exe", "/select,""" & filePath & """") With {.UseShellExecute = False})
                Return
            End If
            Dim parent = Path.GetDirectoryName(filePath)
            If Not String.IsNullOrEmpty(parent) AndAlso Directory.Exists(parent) Then
                OpenFolder(ownerHandle, parent)
                Return
            End If
            Throw New FileNotFoundException("", filePath)
        Catch ex As Exception
            ShellLog.Write("reveal file " & filePath, ex)
            If WpfShellDialogs.Problem(ownerHandle,
                                       Localization.Format(Localization.T("shell_file_open_failed"), filePath, Problems.Cause(ex)),
                                       Localization.T("shell_btn_copy_path"),
                                       offerLogs:=True,
                                       actionGlyph:="action.copy") Then
                CopyText(ownerHandle, filePath)
            End If
        End Try
    End Sub

    Public Function StartFolder(role As String, currentPath As String) As String
        Dim cur = If(currentPath, "").Trim()
        If cur <> "" Then
            Try
                If Directory.Exists(cur) Then Return cur
                Dim parent = Path.GetDirectoryName(cur)
                If Not String.IsNullOrEmpty(parent) AndAlso Directory.Exists(parent) Then Return parent
            Catch
            End Try
        End If
        For Each r In ShellSettings.RecentPaths(role)
            Try
                If Directory.Exists(r) Then Return r
                Dim parent = Path.GetDirectoryName(r)
                If Not String.IsNullOrEmpty(parent) AndAlso Directory.Exists(parent) Then Return parent
            Catch
            End Try
        Next
        Return ""
    End Function

    Public Function OwnerWindowOf(ownerHandle As IntPtr) As System.Windows.Window
        Dim app = System.Windows.Application.Current
        If app Is Nothing Then Return Nothing
        If ownerHandle <> IntPtr.Zero Then
            For Each w As System.Windows.Window In app.Windows
                Dim h = New System.Windows.Interop.WindowInteropHelper(w).Handle
                If h = ownerHandle Then Return w
            Next
        End If
        Return app.MainWindow
    End Function

    Public Function ChooseFolder(ownerHandle As IntPtr, title As String, role As String, currentPath As String, ByRef picked As String) As Boolean
        picked = ""
        Dim dlg As New Microsoft.Win32.OpenFolderDialog() With {
            .Title = title
        }
        Dim initial = StartFolder(role, currentPath)
        If initial <> "" Then dlg.InitialDirectory = initial
        Dim ok = dlg.ShowDialog(OwnerWindowOf(ownerHandle))
        If ok.HasValue AndAlso ok.Value AndAlso Not String.IsNullOrWhiteSpace(dlg.FolderName) Then
            picked = dlg.FolderName
            If Not String.IsNullOrEmpty(role) Then ShellSettings.RememberPath(role, picked)
            Return True
        End If
        Return False
    End Function

    Public Function ChooseFile(ownerHandle As IntPtr, title As String, filter As String, role As String, currentPath As String, ByRef picked As String) As Boolean
        picked = ""
        Dim dlg As New Microsoft.Win32.OpenFileDialog() With {
            .Title = title
        }
        If Not String.IsNullOrEmpty(filter) Then dlg.Filter = filter
        Dim initial = StartFolder(role, currentPath)
        If initial <> "" Then dlg.InitialDirectory = initial
        Dim ok = dlg.ShowDialog(OwnerWindowOf(ownerHandle))
        If ok.HasValue AndAlso ok.Value AndAlso Not String.IsNullOrWhiteSpace(dlg.FileName) Then
            picked = dlg.FileName
            If Not String.IsNullOrEmpty(role) Then ShellSettings.RememberPath(role, picked)
            Return True
        End If
        Return False
    End Function

    Public Function SaveFile(ownerHandle As IntPtr, title As String, filter As String, currentPath As String, ByRef picked As String) As Boolean
        picked = ""
        Dim dlg As New Microsoft.Win32.SaveFileDialog() With {
            .Title = title,
            .OverwritePrompt = False
        }
        If Not String.IsNullOrEmpty(filter) Then dlg.Filter = filter
        Dim initial = StartFolder("", currentPath)
        If initial <> "" Then dlg.InitialDirectory = initial
        Dim ok = dlg.ShowDialog(OwnerWindowOf(ownerHandle))
        If ok.HasValue AndAlso ok.Value AndAlso Not String.IsNullOrWhiteSpace(dlg.FileName) Then
            picked = dlg.FileName
            Return True
        End If
        Return False
    End Function

End Module
