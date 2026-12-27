Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' The Drive channel in the window (FILEDO-0571): this PC's record written when the window opens and rewritten every
' ttl/3, the account's Drive devices offered as send targets, and sending and receiving FILES packets as background
' jobs on the job strip (cancellable, with plain-words outcomes). A PC not signed in to Drive does nothing here.
Partial Public NotInheritable Class CommanderWindow

    Private _driveRecordsTimer As Threading.DispatcherTimer

    Private Sub StartDriveRecords()
        If _driveRecordsTimer IsNot Nothing Then Return
        _driveRecordsTimer = New Threading.DispatcherTimer(Threading.DispatcherPriority.Background, Dispatcher) With {
            .Interval = TimeSpan.FromSeconds(Math.Max(30, ExchangeKitDriveChannel.RefreshIntervalSeconds))}
        AddHandler _driveRecordsTimer.Tick, Sub() RefreshDriveRecords()
        _driveRecordsTimer.Start()
        StartDriveChannel()
    End Sub

    ' Stale own files removed, own record written, others read - off the window's thread; a failure waits for the next tick.
    Private Sub StartDriveChannel()
        Task.Run(Async Function()
                     Try
                         Dim ch = CommanderDriveExchange.Channel()
                         If ch IsNot Nothing Then Await CommanderDriveExchange.StartAsync(ch).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                         CommanderDrive.WriteLog("records: start failed (" & ex.GetType().Name & ")")
                     End Try
                 End Function)
    End Sub

    Private Sub RefreshDriveRecords()
        Task.Run(Async Function()
                     Try
                         Dim ch = CommanderDriveExchange.Channel()
                         If ch IsNot Nothing Then Await CommanderDriveExchange.RefreshAsync(ch).ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                         CommanderDrive.WriteLog("records: refresh failed (" & ex.GetType().Name & ")")
                     End Try
                 End Function)
    End Sub

    ' After a sign-in to the server this PC's Drive record takes the server's device id, so the account's other
    ' devices show this PC once: the record of the earlier id is withdrawn and the channel started again.
    Private Sub RenewDriveIdentity()
        Task.Run(Async Function()
                     Try
                         Await CommanderDriveExchange.AdoptServerIdAsync().ConfigureAwait(False)
                     Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                         CommanderDrive.WriteLog("records: id change failed (" & ex.GetType().Name & ")")
                     End Try
                 End Function)
    End Sub

    ' A quiet poll; when packets wait, one receive job on the strip takes them into the received folder.
    Private Async Sub ReceiveFromDrive()
        Dim ch As ExchangeKitDriveChannel = Nothing
        Dim waiting = Await Task.Run(Async Function()
                                         Try
                                             ch = CommanderDriveExchange.Channel()
                                             Return ch IsNot Nothing AndAlso Await CommanderDriveExchange.HasWaitingAsync(ch).ConfigureAwait(False)
                                         Catch ex As Exception When Not TypeOf ex Is OutOfMemoryException
                                             Return False
                                         End Try
                                     End Function)
        If Not waiting Then Return
        Dim lang = LanguageCode
        Dim folder = ReceivedPlace.OwnFolderPath()
        Dim report As ExchangeDriveReport = Nothing
        StartAddonJob(ExchangeTexts.T("gd.recv.run", lang), folder,
            Function(job, token)
                report = CommanderDriveExchange.ReceiveAllAsync(ch, folder, JobProgress(job), token).GetAwaiter().GetResult()
                If report Is Nothing OrElse report.Stopped Then Return Nothing
                If report.Damaged <> "" OrElse (report.Failed AndAlso report.Paths.Count = 0) Then Return CommanderDriveExchange.ReceiveText(report, lang)
                Return Nothing
            End Function, Nothing, "exchange", Function() CommanderDriveExchange.ReceiveText(report, lang))
    End Sub

    ' "Send to" entries through Google Drive: every device of the account, then each online Drive device the server
    ' does not carry files to.
    Private Function DriveSendEntries(c As ActionContext) As List(Of Tuple(Of String, Action))
        Dim list As New List(Of Tuple(Of String, Action))()
        If SendRefusal(c) <> "" OrElse Not CommanderDrive.IsSignedIn() Then Return list
        list.Add(Tuple.Create(ExchangeTexts.T("gd.sendAll", LanguageCode), New Action(Sub() SendThroughDrive(Nothing, c))))
        Dim viaDrive = AccountDevices(CurrentState()).Where(Function(m) m.SendRoute = DeviceSendRoute.Drive).Select(Function(m) m.DriveDevice)
        For Each d In CommanderDriveExchange.Targets(viaDrive).Take(MenuTargets)
            Dim target = d
            list.Add(Tuple.Create(String.Format(ExchangeTexts.T("gd.sendTo", LanguageCode),
                                                CommanderExchange.NameWithProgram(target.Name, target.Product, LanguageCode)),
                                  New Action(Sub() SendThroughDrive(target, c))))
        Next
        Return list
    End Function

    ' One background job: folders are packed into zips, then the files go up as one packet (manifest last).
    Friend Sub SendThroughDrive(target As ExchangeKitDriveDevice, c As ActionContext)
        Dim refusal = SendRefusal(c)
        If refusal <> "" Then
            ShowNote(If(c?.Host, ActiveHost), ExchangeTexts.T(refusal, LanguageCode))
            Return
        End If
        Dim paths = c.Paths
        Dim lang = LanguageCode
        Dim cli = Places.FindCli()
        Dim text = ""
        StartAddonJob(String.Format(ExchangeTexts.T("gd.send.run", lang), ItemsText(paths)), c.Folder,
            Function(job, token)
                Dim staging = Path.Combine(CommanderTemp.Root, "send", Guid.NewGuid().ToString("N").Substring(0, 8))
                Try
                    Dim problem = ""
                    Dim files = ExchangeSend.Prepare(paths, staging, cli, lang, token, problem)
                    If token.IsCancellationRequested Then Return Nothing
                    If files Is Nothing Then Return problem
                    Dim ch = CommanderDriveExchange.Channel()
                    If ch Is Nothing Then Return ExchangeTexts.T("gd.failed", lang)
                    Dim result = CommanderDriveExchange.SendAsync(ch, files, target, JobProgress(job), token).GetAwaiter().GetResult()
                    text = CommanderDriveExchange.SendText(result, files.Count, lang)
                    CommanderDrive.WriteLog("send: " & result.Outcome.ToString())
                    Return If(result.Succeeded OrElse result.Outcome = ExchangeKitDriveSendOutcome.Cancelled, Nothing, text)
                Finally
                    Try
                        If Directory.Exists(staging) Then Directory.Delete(staging, True)
                    Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                        ' CommanderTemp.Sweep takes what stays behind
                    End Try
                End Try
            End Function, Nothing, "exchange", Function() text)
    End Sub

    Private Shared Function JobProgress(job As StripJob) As IProgress(Of ExchangeKitDriveProgress)
        Return New Progress(Of ExchangeKitDriveProgress)(
            Sub(p)
                job.DoneBytes = p.DoneBytes
                job.TotalBytes = p.TotalBytes
                If p.TotalBytes > 0 Then job.Percent = CInt(Math.Min(100L, p.DoneBytes * 100L \ p.TotalBytes))
            End Sub)
    End Function
End Class
