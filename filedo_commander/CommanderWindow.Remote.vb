Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Controls.Primitives

' Other devices' folders in the window (FILEDO-0452): each device's published folders in its drive-menu sub-menu, its
' right-click menu and its window; a protected folder asks its PIN once per session. In a device folder F3 and Enter
' show a temporary copy, F5 and F6 run one job each way between it and a folder of this PC, F7 makes a folder and F8
' deletes after the usual question - where the device's folder allows them. The virtual providers use the same
' strip job with a staged handoff and preserve their existing read-only and copy-only rules.
Partial Public Class CommanderWindow

    Private _deviceViews As ArchiveViews
    Friend Property RetryHandlerForTest As Action(Of List(Of DeviceTransferFailure))
    Friend Property FailureReportHandlerForTest As Action(Of DeviceTransfer, Action)
    Friend Const InlineFailureLimit As Integer = 3

    Private Shared ReadOnly OnDeviceDeletes As New HashSet(Of String)(StringComparer.Ordinal) From {
        "files.delete", "files.deleteNow", "files.deleteCursor"}

    Private Sub AttachDeviceFolders()
        _deviceViews = New ArchiveViews() With {.Source = DevicePlace.Current}
        AddHandler Closed, Sub() _deviceViews.RemoveAll()
    End Sub

    ' Reads the account's folders in the background (the menus show the last list).
    Private Shared _foldersReading As Integer
    Private Shared _foldersRefreshPending As Integer
    Private Shared _foldersReadAt As DateTime = DateTime.MinValue
    Friend Shared Sub RefreshDeviceFoldersSoon(Optional force As Boolean = False)
        If Not force AndAlso DateTime.UtcNow - _foldersReadAt < TimeSpan.FromSeconds(10) Then Return
        If Interlocked.Exchange(_foldersReading, 1) = 1 Then
            If force Then Volatile.Write(_foldersRefreshPending, 1)
            Return
        End If
        Volatile.Write(_foldersRefreshPending, 0)
        Task.Run(Async Function()
                     Try
                         Do
                             Try
                                 _foldersReadAt = DateTime.UtcNow
                                 Await DeviceSessions.ReadFoldersAsync().ConfigureAwait(False)
                             Catch
                                 ' the menu keeps the last list; opening a folder says why it cannot
                             End Try
                         Loop While Interlocked.Exchange(_foldersRefreshPending, 0) = 1
                     Finally
                         Interlocked.Exchange(_foldersReading, 0)
                     End Try
                 End Function)
    End Sub

    ' The device's folders as menu entries (name, open); a folder this Commander cannot open stays listed, disabled.
    Friend Function DeviceFolderEntries(row As ExchangeDeviceRow, host As PanelHost) As List(Of MenuItem)
        Dim items As New List(Of MenuItem)()
        For Each f In DeviceSessions.FoldersOf(row.DeviceId)
            Dim folder = f
            Dim line = FolderLine(folder)
            Dim mi As New MenuItem() With {.Header = line.Replace("_", "__"), .IsEnabled = folder.CanOpen}
            Dim glyph = If(folder.RequiresPin, "exch.folderLocked", If(folder.IsDrive, MenuGlyphs.ForDriveType(DevicePlace.DriveTypeOf(folder.Drive.DriveType)), "exch.folder"))
            SetMenuIcon(mi, If(folder.RequiresPin OrElse Not folder.IsDrive, MenuGlyphs.ForRole(glyph), glyph))
            System.Windows.Automation.AutomationProperties.SetName(mi, line)
            If Not folder.CanOpen Then mi.ToolTip = ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Unsupported), LanguageCode)
            AddHandler mi.Click, Sub() OpenDeviceFolder(If(host, ActiveHost), folder)
            items.Add(mi)
        Next
        Return items
    End Function

    Private Function FolderLine(f As DeviceFolder) As String
        Dim label = If(f.IsDrive, DevicePlace.DriveRowText(f, LanguageCode), f.Name)
        Dim line = String.Format(ExchangeTexts.T("exch.folder.open", LanguageCode), label)
        If f.RequiresPin Then line &= "  (" & ExchangeTexts.T("exch.folder.pinMark", LanguageCode) & ")"
        If Not f.CanOpen Then line &= "  (" & ExchangeTexts.T("exch.folder.cannotOpen", LanguageCode) & ")"
        Return line
    End Function

    ' Opens a folder in the panel; a protected one asks its PIN first unless this session has it.
    Friend Sub OpenDeviceFolder(host As PanelHost, f As DeviceFolder)
        If Not f.CanOpen Then
            ShowNote(host, ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Unsupported), LanguageCode))
            Return
        End If
        Dim entry = DeviceSessions.EntryId()
        If entry Is Nothing Then
            ShowNote(host, ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.SignIn), LanguageCode))
            Return
        End If
        If f.RequiresPin AndAlso DevicePins.Get(entry, f.ResourceId) Is Nothing Then
            Dim pin = PinPrompt.Ask(Me, f.DeviceName & " - " & f.Name, LanguageCode, AddressOf Role)
            If String.IsNullOrEmpty(pin) Then Return
            DevicePins.Put(entry, f.ResourceId, pin)
            DeviceSessions.Drop(f.ResourceId)
        End If
        host.NavigateTo(DevicePlace.PathOf(f.ResourceId))
    End Sub

    ' F3, Enter, Shift+F3, Alt+F3 and Alt+Shift+F4 in a device folder: temporary copies, gone with the viewer.
    Friend Function OpenOnDevice(c As ActionContext, viewer As String, Optional mode As CopyOpenMode = CopyOpenMode.DefaultEnter) As Boolean
        If c Is Nothing OrElse Not DevicePlace.IsDevicePath(c.Folder) Then Return False
        Dim names = TempCopyNames(c, mode)
        If names.Count = 0 Then Return True
        Dim folder = c.Folder
        Dim views = _deviceViews
        Task.Run(Function()
                     Dim session As String = Nothing
                     Dim problem As String = Nothing
                     Dim copies = views.CopyOut(folder, names, session, problem)
                     Return Tuple.Create(copies, session, problem)
                 End Function).ContinueWith(
            Sub(t) Dispatcher.BeginInvoke(
                Sub()
                    If t.IsFaulted OrElse t.Result.Item1 Is Nothing OrElse t.Result.Item1.Any(Function(x) x Is Nothing) Then
                        If Not t.IsFaulted AndAlso t.Result.Item2 IsNot Nothing Then views.Remove(t.Result.Item2)
                        ShowNote(ActiveHost, TF("arc.copyFailed", If(t.IsFaulted, t.Exception.GetBaseException().Message, t.Result.Item3)))
                        Return
                    End If
                    ShowViewCopies(views, t.Result.Item1, t.Result.Item2, viewer, mode)
                End Sub))
        Return True
    End Function

    ' Actions allowed directly inside another device's published exchange folder.
    Friend Shared Function IsAllowedOnDevice(actionId As String) As Boolean
        Return OnDeviceDeletes.Contains(actionId) OrElse actionId = "folder.new" OrElse actionId = "file.rename"
    End Function

    ' Pure validation helper for remote in-place rename (Shift+F6 / F2).
    Friend Shared Function ValidateDeviceRename(folder As String, oldName As String, rawNewName As String,
                                                ByRef resourceId As String, ByRef fromEntry As String,
                                                ByRef toEntry As String, ByRef errorKey As String) As Boolean
        resourceId = Nothing
        fromEntry = ""
        toEntry = ""
        errorKey = ""
        Dim inner As String = Nothing
        If Not DevicePlace.Split(folder, resourceId, inner) Then Return False
        If String.IsNullOrEmpty(oldName) Then Return False
        Dim newName = If(rawNewName, "").Trim()
        If newName.Length = 0 OrElse String.Equals(newName, oldName, StringComparison.Ordinal) Then Return False
        If Not ValidName(newName, False) Then
            errorKey = "run.badName"
            Return False
        End If
        Try
            fromEntry = DevicePaths.Join(inner, oldName)
            toEntry = DevicePaths.Join(inner, newName)
        Catch ex As DeviceFailure
            errorKey = "run.badName"
            Return False
        End Try
        Return True
    End Function

    ' In a device folder: F8 deletes after the question, F7 makes a folder, Shift+F6 / F2 renames in place,
    ' F5/F6 go to CopyWithDevice; other changes in place answer one line. False when the folder is not a device
    ' folder or the action is not a change.
    Friend Function OnDeviceFolder(action As CommanderAction, c As ActionContext) As Boolean
        If action Is Nothing OrElse Not DevicePlace.IsDevicePath(c.Folder) Then Return False
        Dim host = If(c.Host, ActiveHost)
        If OnDeviceDeletes.Contains(action.Id) Then
            DeleteOnDevice(c)
            Return True
        End If
        If action.Id = "folder.new" Then
            NewFolderOnDevice(host, c.Folder)
            Return True
        End If
        If action.Id = "file.rename" Then
            RenameOnDevice(c)
            Return True
        End If
        If action.Id.StartsWith("files.copy", StringComparison.Ordinal) AndAlso action.Id <> "files.copyHere" Then Return False
        If action.Id.StartsWith("files.move", StringComparison.Ordinal) Then Return False
        If Not ChangesInPlace.Contains(action.Id) Then Return False
        ShowNote(host, ExchangeTexts.T("exch.folder.notHere", LanguageCode))
        Return True
    End Function

    Private Sub RenameOnDevice(c As ActionContext)
        Dim item = If(c.CursorItem IsNot Nothing AndAlso Not c.CursorItem.IsParent, c.CursorItem, c.Items.FirstOrDefault(Function(i) Not i.IsParent))
        If item Is Nothing OrElse String.IsNullOrEmpty(c.Folder) Then Return
        Dim host = If(c.Host, ActiveHost)
        Dim oldName = item.Name
        Dim stem = If(item.IsFolder, oldName.Length, Path.GetFileNameWithoutExtension(oldName).Length)
        Dim answer = TextPrompt.Ask(Me, ActionTexts.ActionName("file.rename", LanguageCode),
                                    DevicePlace.DisplayPath(c.Folder, LanguageCode) & Environment.NewLine & TF("dlg.newName", oldName),
                                    oldName, TT("hed.ok"), LanguageCode, AddressOf Role, stem)
        If answer Is Nothing Then Return
        Dim id As String = Nothing
        Dim fromEntry As String = ""
        Dim toEntry As String = ""
        Dim errorKey As String = ""
        If Not ValidateDeviceRename(c.Folder, oldName, answer, id, fromEntry, toEntry, errorKey) Then
            If errorKey.Length > 0 Then ShowNote(host, TT(errorKey))
            Return
        End If
        Dim newName = answer.Trim()
        Dim lang = LanguageCode
        StartAddonJob(String.Format(ExchangeTexts.T("exch.folder.run.rename", lang), oldName, newName), c.Folder,
            Function(job, token)
                Try
                    DeviceTransfer.Rename(id, fromEntry, toEntry, token)
                    Return Nothing
                Catch ex As DeviceFailure
                    Return oldName & ": " & ex.Words(lang)
                End Try
            End Function, host, "exchange")
    End Sub

    Private Sub NewFolderOnDevice(host As PanelHost, folder As String)
        Dim id As String = Nothing, inner As String = Nothing
        If Not DevicePlace.Split(folder, id, inner) Then Return
        Dim answer = TextPrompt.Ask(Me, TT("fkey.f7"),
                                    DevicePlace.DisplayPath(folder, LanguageCode) & Environment.NewLine & TT("dlg.name"),
                                    "", TT("dlg.create"), LanguageCode, AddressOf Role,
                                    helpSurface:=CommanderHelpContent.NewFolder,
                                    offered:=TcTakeover.ReadList(_store.SharedPart, TcTakeover.NewFolderSetting))
        Dim name = If(answer, "").Trim()
        If name.Length = 0 Then Return
        If Not ValidName(name, True) Then
            ShowNote(host, TT("run.badName"))
            Return
        End If
        Dim entry = DevicePaths.Join(inner, name)
        StartAddonJob(String.Format(ExchangeTexts.T("exch.folder.run.mkdir", LanguageCode), name), folder,
            Function(job, token)
                Try
                    DeviceTransfer.MakeFolder(id, entry, token)
                    Return Nothing
                Catch ex As DeviceFailure
                    Return name & ": " & ex.Words(Nothing)
                End Try
            End Function, host, "exchange")
    End Sub

    ' Delete prompt for a device folder: uses the Recycle Bin wording naming the device when it reports bin deletes,
    ' otherwise keeps the permanent-delete wording.
    Friend Shared Sub DeviceDeleteQuestion(folder As DeviceFolder, what As String, lang As String,
                                           ByRef question As String, ByRef yesText As String)
        If folder IsNot Nothing AndAlso folder.RecycleBin Then
            Dim device = If(String.IsNullOrWhiteSpace(folder.DeviceName), folder.Name, folder.DeviceName.Trim())
            question = String.Format(ExchangeTexts.T("exch.folder.ask.deleteBin", lang), what, device)
            yesText = CommanderText.T("ask.deleteFolder.yes", lang)
        Else
            question = String.Format(ExchangeTexts.T("exch.folder.ask.delete", lang), what)
            yesText = CommanderText.T("fkey.f8", lang)
        End If
    End Sub

    Private Sub DeleteOnDevice(c As ActionContext)
        Dim id As String = Nothing, inner As String = Nothing
        If Not DevicePlace.Split(c.Folder, id, inner) Then Return
        Dim chosen = c.Items.Where(Function(i) Not i.IsParent).ToList()
        If chosen.Count = 0 Then Return
        Dim what = ItemsText(chosen.Select(Function(i) i.Name).ToList())
        Dim question As String = ""
        Dim yesText As String = ""
        DeviceDeleteQuestion(DeviceSessions.FolderOf(id), what, LanguageCode, question, yesText)
        If Not ConfirmPrompt.Ask(Me, TT("fkey.f8"),
                                 DevicePlace.DisplayPath(c.Folder, LanguageCode) & Environment.NewLine & question,
                                 yesText, LanguageCode, AddressOf Role, helpSurface:=CommanderHelpContent.Delete, confirmIsDefault:=True) Then Return
        StartAddonJob(String.Format(ExchangeTexts.T("exch.folder.run.delete", LanguageCode), what), c.Folder,
            Function(job, token)
                Dim failed As New List(Of String)()
                For Each victim In chosen
                    If token.IsCancellationRequested Then Exit For
                    Try
                        DeviceTransfer.DeleteTree(id, DevicePaths.Join(inner, victim.Name), victim.IsFolder, token)
                    Catch ex As DeviceFailure
                        failed.Add(victim.Name & ": " & ex.Words(Nothing))
                        If ex.IsTransport Then Exit For
                    End Try
                Next
                Return If(failed.Count = 0, Nothing, String.Join("; ", failed))
            End Function, c.Host, "exchange")
    End Sub

    ' Why a copy between these two places is refused ("" when it can run).
    Friend Shared Function DeviceCopyRefusal(fromFolder As String, toFolder As String) As String
        Return DeviceBridge.Refusal(fromFolder, toFolder, False)
    End Function

    ' F5/F6 (and their Background and Queue keys) with a device folder on either side: one job. False when none is.
    Friend Function CopyWithDevice(c As ActionContext, move As Boolean, place As JobPlace?) As Boolean
        Dim other = If(OtherHost.View.Folder, "")
        If Not DevicePlace.IsDevicePath(c.Folder) AndAlso Not DevicePlace.IsDevicePath(other) Then Return False
        Dim host = If(c.Host, ActiveHost)
        Dim names = c.Items.Where(Function(i) Not i.IsParent).Select(Function(i) i.Name).ToList()
        If names.Count = 0 Then Return True
        Dim destination As String
        Dim chosenPlace As JobPlace = JobPlace.Start
        If place.HasValue Then
            destination = other
            chosenPlace = place.Value
        Else
            Dim choice As JobChoice = Nothing
            Dim title = TT(If(move, "fkey.f6", "fkey.f5"))
            Dim promptLabel = TF(If(move, "dlg.moveTo", "dlg.copyTo"), ItemsText(names))
            Dim answer As String
            If CopyPromptForTest IsNot Nothing Then
                Dim mocked = CopyPromptForTest.Invoke(title, promptLabel, DevicePlace.DisplayPath(other, LanguageCode), Not move, SavedWay())
                answer = mocked?.Item1
                choice = mocked?.Item2
            Else
                answer = CopyMovePrompt.Ask(Me, title, promptLabel, other, Not move, SavedWay(),
                                            JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role, choice, SavedEnter())
            End If
            If choice Is Nothing Then Return True
            destination = DevicePlace.ResolveDestination(c.Folder, answer, other, LanguageCode)
            If destination Is Nothing Then
                If Not String.IsNullOrWhiteSpace(answer) Then ShowNote(host, ExchangeTexts.T("exch.folder.copyFirst", LanguageCode))
                Return True
            End If
            chosenPlace = choice.Place
        End If
        If destination Is Nothing Then Return True
        Return StartDeviceTransfer(c, destination, move, chosenPlace)
    End Function

    ' Starts a copy or move where at least one side is a device folder, after destination resolution.
    Friend Function StartDeviceTransfer(c As ActionContext, destination As String, move As Boolean,
                                        Optional chosenPlace As JobPlace = JobPlace.Start) As Boolean
        Dim host = If(c.Host, ActiveHost)
        Dim names = c.Items.Where(Function(i) Not i.IsParent).Select(Function(i) i.Name).ToList()
        If names.Count = 0 Then Return True
        Dim refusal = DeviceBridge.Refusal(c.Folder, destination, move)
        If refusal <> "" Then
            ShowNote(host, TT(refusal))
            Return True
        End If
        Dim sourceHost = host
        Dim targetHost = If(String.Equals(OtherHost.View.Folder, destination, StringComparison.OrdinalIgnoreCase), OtherHost, Nothing)
        Dim lang = LanguageCode
        Dim kind = If(move, RunKind.Move, RunKind.Copy)
        If DeviceBridge.IsVirtual(c.Folder) AndAlso DeviceBridge.IsVirtual(destination) Then
            Dim opened = If(SecretPlace.IsInside(c.Folder), SecretPlace.Current.SessionOf(SecretPlace.ContainerOf(c.Folder), Me), Nothing)
            If SecretPlace.IsInside(c.Folder) AndAlso opened Is Nothing Then
                ShowNote(host, TT("sec.closed"))
                Return True
            End If
            Dim fromFolder = c.Folder
            Dim target = destination
            Dim lastTransfer As DeviceTransfer = Nothing
            Dim startedJob = StartAddonJob(String.Format(ExchangeTexts.T(If(move, "exch.folder.run.moveOut", "exch.folder.run.out"), lang), ItemsText(names), DevicePlace.DisplayPath(target, lang)), fromFolder,
                Function(job, token)
                    Dim transfer As New DeviceTransfer()
                    lastTransfer = transfer
                    WatchDevice(job, transfer)
                    DeviceBridge.Copy(fromFolder, target, names, move, opened, transfer, token)
                    If move Then Dispatcher.BeginInvoke(Sub() sourceHost.Reread())
                    Return DeviceSummary(transfer, token, lang)
                End Function, targetHost, "exchange", done:=Function() DatesNote(lastTransfer, lang), released:=ReleaseSourceMarks(c.Paths),
                onProblem:=Sub(noteHost, shown) ShowDeviceTransferProblem(noteHost, shown, lastTransfer, sourceHost, targetHost, target, move, lang))
            OpenLocalProgressLater(startedJob, chosenPlace, kind)
            Return True
        End If
        If DevicePlace.IsDevicePath(c.Folder) Then
            Dim id As String = Nothing, inner As String = Nothing
            DevicePlace.Split(c.Folder, id, inner)
            Dim target = destination
            Dim lastTransfer As DeviceTransfer = Nothing
            Dim startedJob = StartAddonJob(String.Format(ExchangeTexts.T(If(move, "exch.folder.run.moveOut", "exch.folder.run.out"), lang), ItemsText(names), DevicePlace.DisplayPath(target, lang)), c.Folder,
                Function(job, token)
                    Dim transfer As New DeviceTransfer()
                    lastTransfer = transfer
                    WatchDevice(job, transfer)
                    transfer.CopyOut(id, inner, names, target, move, token)
                    If move Then Dispatcher.BeginInvoke(Sub() sourceHost.Reread())
                    Return DeviceSummary(transfer, token, lang)
                End Function, targetHost, "exchange", done:=Function() DatesNote(lastTransfer, lang), released:=ReleaseSourceMarks(c.Paths),
                onProblem:=Sub(noteHost, shown) ShowDeviceTransferProblem(noteHost, shown, lastTransfer, sourceHost, targetHost, target, move, lang))
            OpenLocalProgressLater(startedJob, chosenPlace, kind)
            Return True
        End If
        Dim toId As String = Nothing, toInner As String = Nothing
        DevicePlace.Split(destination, toId, toInner)
        Dim sources = names.Select(Function(n) Path.Combine(c.Folder, n)).ToList()
        Dim lastInTransfer As DeviceTransfer = Nothing
        Dim inJob = StartAddonJob(String.Format(ExchangeTexts.T(If(move, "exch.folder.run.moveIn", "exch.folder.run.in"), lang), ItemsText(names), DevicePlace.DisplayPath(destination, lang)), destination,
            Function(job, token)
                Dim transfer As New DeviceTransfer()
                lastInTransfer = transfer
                WatchDevice(job, transfer)
                transfer.CopyIn(sources, toId, toInner, move, token)
                If move Then Dispatcher.BeginInvoke(Sub() sourceHost.Reread())
                Return DeviceSummary(transfer, token, lang)
            End Function, targetHost, "exchange", done:=Function() DatesNote(lastInTransfer, lang), released:=ReleaseSourceMarks(c.Paths),
            onProblem:=Sub(noteHost, shown) ShowDeviceTransferProblem(noteHost, shown, lastInTransfer, sourceHost, targetHost, destination, move, lang))
        OpenLocalProgressLater(inJob, chosenPlace, kind)
        Return True
    End Function

    ' Copies the transfer's live progress snapshot onto a strip job row.
    Friend Shared Sub ApplyTransferProgress(job As StripJob, transfer As DeviceTransfer)
        If job Is Nothing OrElse transfer Is Nothing Then Return
        job.DoneItems = transfer.Done
        job.TotalItems = transfer.Total
        job.DoneBytes = transfer.BytesDone
        job.TotalBytes = transfer.BytesTotal
        job.TransferPhase = transfer.PhaseKey
        job.SpeedBps = transfer.SpeedBps
        job.SecondsLeft = transfer.SecondsLeft
        job.Percent = If(transfer.Percent >= 0, transfer.Percent,
                         If(transfer.BytesTotal > 0, CInt(Math.Min(100L, (100L * transfer.BytesDone) \ transfer.BytesTotal)),
                            If(transfer.Total = 0, -1, CInt(Math.Min(100L, (100L * transfer.Done) \ transfer.Total)))))
    End Sub

    ' The job line follows the transfer's files, bytes, phase, speed and time left.
    Private Sub WatchDevice(job As StripJob, transfer As DeviceTransfer)
        transfer.FilesTarget = job.Files
        Dim lastPaint = DateTime.MinValue
        Dim lastPhase = ""
        Dim lastDone = -1
        AddHandler transfer.Progressed,
            Sub()
                ApplyTransferProgress(job, transfer)
                Dim now = DateTime.UtcNow
                Dim phaseChanged = Not String.Equals(job.TransferPhase, lastPhase, StringComparison.Ordinal)
                Dim doneChanged = transfer.Done <> lastDone
                If Not phaseChanged AndAlso Not doneChanged AndAlso job.Percent < 100 AndAlso
                   (now - lastPaint).TotalMilliseconds < 250 Then Return
                lastPaint = now
                lastPhase = job.TransferPhase
                lastDone = transfer.Done
                Dispatcher.BeginInvoke(Sub() RefreshStrip())
            End Sub
    End Sub

    Friend Shared Function RetryableDeviceFailures(failures As IList(Of DeviceTransferFailure)) As List(Of DeviceTransferFailure)
        Dim result As New List(Of DeviceTransferFailure)()
        If failures Is Nothing OrElse failures.Count = 0 Then Return result
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each f In failures
            If f Is Nothing OrElse String.IsNullOrEmpty(f.SourcePath) OrElse String.IsNullOrEmpty(f.TargetPath) Then Continue For
            If String.IsNullOrEmpty(f.SourceResourceId) AndAlso String.IsNullOrEmpty(f.TargetResourceId) Then Continue For
            Dim key = f.SourceResourceId & "|" & f.SourcePath & "|" & f.TargetResourceId & "|" & f.TargetPath
            If seen.Add(key) Then result.Add(f)
        Next
        Return result
    End Function

    Friend Shared Function DeviceFailureEntries(transfer As DeviceTransfer, lang As String) As List(Of Tuple(Of String, String))
        Dim entries As New List(Of Tuple(Of String, String))()
        If transfer Is Nothing Then Return entries
        If transfer.Failures.Count > 0 Then
            For Each f In transfer.Failures
                If f Is Nothing Then Continue For
                Dim rawName = If(Not String.IsNullOrWhiteSpace(f.RelativePath), f.RelativePath,
                                 If(Not String.IsNullOrWhiteSpace(f.SourcePath), Path.GetFileName(f.SourcePath.Replace("/"c, "\"c)),
                                    Path.GetFileName(If(f.TargetPath, "").Replace("/"c, "\"c))))
                Dim rawReason = If(f.Failure IsNot Nothing, f.Failure.Words(lang),
                                   If(Not String.IsNullOrWhiteSpace(f.Reason), f.Reason,
                                      ExchangeTexts.T(DeviceFailure.TextKey(f.Kind), lang)))
                entries.Add(Tuple.Create(DevicePlace.SanitizeText(rawName, lang), DevicePlace.SanitizeText(rawReason, lang)))
            Next
            Return entries
        End If
        If transfer.Unfinished.Count > 0 AndAlso transfer.Broke IsNot Nothing Then
            Dim reason = DevicePlace.SanitizeText(transfer.Broke.Words(lang), lang)
            For Each u In transfer.Unfinished
                entries.Add(Tuple.Create(DevicePlace.SanitizeText(u, lang), reason))
            Next
            Return entries
        End If
        If transfer.Problems.Count > 0 Then
            For Each p In transfer.Problems
                Dim clean = DevicePlace.SanitizeText(p, lang)
                Dim sep = clean.IndexOf(": ", StringComparison.Ordinal)
                If sep > 0 Then
                    entries.Add(Tuple.Create(clean.Substring(0, sep).Trim(), clean.Substring(sep + 2).Trim()))
                Else
                    entries.Add(Tuple.Create("", clean))
                End If
            Next
            Return entries
        End If
        If transfer.Unfinished.Count > 0 Then
            Dim reason = DevicePlace.SanitizeText(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed), lang), lang)
            For Each u In transfer.Unfinished
                entries.Add(Tuple.Create(DevicePlace.SanitizeText(u, lang), reason))
            Next
        End If
        Return entries
    End Function

    Friend Shared Function DeviceFailureLine(entry As Tuple(Of String, String)) As String
        If entry Is Nothing Then Return ""
        Dim name = If(entry.Item1, "").Trim()
        Dim reason = If(entry.Item2, "").Trim()
        If name.Length = 0 Then Return reason
        If reason.Length = 0 Then Return name
        Return name & " (" & reason & ")"
    End Function

    Friend Shared Function DeviceSummaryHeader(done As Integer, total As Integer, failedCount As Integer, lang As String) As String
        Dim shownTotal = Math.Max(total, done + failedCount)
        Return String.Format(ExchangeTexts.T("exch.folder.partial", lang), done, shownTotal, failedCount)
    End Function

    ' The one sentence of a transfer whose files arrived without their own dates; Nothing when the dates were kept.
    Friend Shared Function DatesNote(transfer As DeviceTransfer, lang As String) As String
        If transfer Is Nothing OrElse Not transfer.DatesNotKept Then Return Nothing
        Dim computer = ExchangeDeviceName.HostPart(transfer.DatesNotKeptOn)
        Return ExchangeTexts.T("exch.folder.datesLost", lang).Replace(" {0}", If(computer.Length = 0, "", " " & computer))
    End Function

    ' Nothing when everything came through (or a stop with no problem); else the failures, then the lost dates.
    Friend Shared Function DeviceSummary(transfer As DeviceTransfer, token As CancellationToken, lang As String) As String
        Dim failures = FailureSummary(transfer, token, lang)
        Dim dates = DatesNote(transfer, lang)
        Return If(failures Is Nothing OrElse dates Is Nothing, failures, failures & ". " & dates)
    End Function

    ' A failure-focused summary with no copied-file wall.
    Private Shared Function FailureSummary(transfer As DeviceTransfer, token As CancellationToken, lang As String) As String
        If transfer Is Nothing Then Return Nothing
        If transfer.Failures.Count = 0 AndAlso transfer.Problems.Count = 0 AndAlso transfer.Unfinished.Count = 0 Then Return Nothing
        If token.IsCancellationRequested AndAlso transfer.Failures.Count = 0 AndAlso transfer.Problems.Count = 0 Then Return Nothing
        Dim entries = DeviceFailureEntries(transfer, lang)
        If entries.Count = 0 Then Return Nothing
        If transfer.Failures.Count = 0 AndAlso transfer.Unfinished.Count = 0 AndAlso transfer.Done = transfer.Total Then
            Return String.Join("; ", entries.Take(InlineFailureLimit).Select(AddressOf DeviceFailureLine))
        End If
        Dim total = Math.Max(transfer.Total, transfer.Done + entries.Count)
        If entries.Count = 1 Then
            If entries(0).Item1.Length = 0 Then Return entries(0).Item2
            Return String.Format(ExchangeTexts.T("exch.folder.partial.one", lang), transfer.Done, total, entries(0).Item1, entries(0).Item2)
        End If
        Dim header = DeviceSummaryHeader(transfer.Done, total, entries.Count, lang)
        Dim shown = String.Join("; ", entries.Take(InlineFailureLimit).Select(AddressOf DeviceFailureLine))
        Dim hidden = entries.Count - InlineFailureLimit
        Dim text = header & " " & shown
        If hidden > 0 Then text &= " " & String.Format(ExchangeTexts.T("exch.folder.partial.more", lang), hidden)
        Return text
    End Function

    Friend Sub ShowDeviceTransferProblem(noteHost As PanelHost, shownProblem As String, transfer As DeviceTransfer,
                                         sourceHost As PanelHost, targetHost As PanelHost, destination As String,
                                         move As Boolean, lang As String)
        Dim host = If(noteHost, ActiveHost)
        Dim retryItems = RetryableDeviceFailures(transfer?.Failures)
        Dim entries = DeviceFailureEntries(transfer, lang)
        Dim retryLabel As String = Nothing
        Dim retryAction As Action = Nothing
        If retryItems.Count > 0 Then
            retryLabel = ExchangeTexts.T("exch.folder.retry", lang)
            retryAction = Sub()
                              host.HideInfo()
                              If RetryHandlerForTest IsNot Nothing Then
                                  RetryHandlerForTest.Invoke(retryItems)
                              Else
                                  StartRetryDeviceFailures(retryItems, sourceHost, targetHost, destination, move)
                              End If
                          End Sub
        End If
        Dim detailsLabel As String = Nothing
        Dim detailsAction As Action = Nothing
        If entries.Count > 1 Then
            detailsLabel = ExchangeTexts.T("exch.folder.failed.show", lang)
            detailsAction = Sub()
                                If FailureReportHandlerForTest IsNot Nothing Then
                                    FailureReportHandlerForTest.Invoke(transfer, retryAction)
                                Else
                                    DeviceFailureReportWindow.Show(Me, transfer, lang, AddressOf Role, retryAction)
                                End If
                            End Sub
        End If
        ShowNote(host, shownProblem, retryLabel, retryAction, PanelInfoTone.Warning, detailsLabel, detailsAction)
    End Sub

    Friend Function StartRetryDeviceFailures(failures As IList(Of DeviceTransferFailure), sourceHost As PanelHost,
                                              targetHost As PanelHost, destination As String, move As Boolean,
                                              Optional chosenPlace As JobPlace = JobPlace.Start) As StripJob
        Dim retryItems = RetryableDeviceFailures(failures)
        If retryItems.Count = 0 Then Return Nothing
        Dim lang = LanguageCode
        Dim names = retryItems.Select(Function(f) If(Not String.IsNullOrWhiteSpace(f.RelativePath), f.RelativePath, Path.GetFileName(f.SourcePath.Replace("/"c, "\"c)))).ToList()
        Dim kind = If(move, RunKind.Move, RunKind.Copy)
        Dim describe = String.Format(ExchangeTexts.T("exch.folder.run.retry", lang), ItemsText(names), DevicePlace.DisplayPath(destination, lang))
        Dim lastTransfer As DeviceTransfer = Nothing
        Dim job = StartAddonJob(describe, destination,
            Function(stripJob, token)
                Dim transfer As New DeviceTransfer()
                lastTransfer = transfer
                WatchDevice(stripJob, transfer)
                transfer.RetryFailures(retryItems, token)
                If move Then Dispatcher.BeginInvoke(Sub() sourceHost?.Reread())
                Return DeviceSummary(transfer, token, lang)
            End Function, targetHost, "exchange", done:=Function() DatesNote(lastTransfer, lang),
            onProblem:=Sub(noteHost, shown) ShowDeviceTransferProblem(noteHost, shown, lastTransfer, sourceHost, targetHost, destination, move, lang))
        OpenLocalProgressLater(job, chosenPlace, kind)
        Return job
    End Function
End Class

' Resizable list of files that failed to copy, with peer reasons and an optional Try again button.
Public NotInheritable Class DeviceFailureReportWindow
    Public Shared Sub Show(owner As Window, transfer As DeviceTransfer, lang As String,
                           role As Func(Of String, Brush), Optional onRetry As Action = Nothing)
        Build(owner, transfer, lang, role, onRetry).ShowDialog()
    End Sub

    Friend Shared Function Build(owner As Window, transfer As DeviceTransfer, lang As String,
                                 role As Func(Of String, Brush), Optional onRetry As Action = Nothing) As Window
        Dim pal = DialogPalette.Resolve(owner, role)
        Dim w = MakeWindow(ExchangeTexts.T("exch.folder.failed.title", lang), pal)
        If owner IsNot Nothing Then
            w.FontFamily = owner.FontFamily
            If owner.IsVisible Then w.Owner = owner
        End If
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.MinWidth = 420
        w.MinHeight = 260
        w.Width = Math.Min(900, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(560, SystemParameters.WorkArea.Height * 0.6)

        Dim entries = CommanderWindow.DeviceFailureEntries(transfer, lang)
        Dim total = If(transfer Is Nothing, entries.Count, Math.Max(transfer.Total, transfer.Done + entries.Count))
        Dim done = If(transfer Is Nothing, 0, transfer.Done)
        Dim headerText As String
        If entries.Count = 1 AndAlso entries(0).Item1.Length > 0 Then
            headerText = String.Format(ExchangeTexts.T("exch.folder.partial.one", lang), done, total, entries(0).Item1, entries(0).Item2)
        Else
            headerText = CommanderWindow.DeviceSummaryHeader(done, total, entries.Count, lang)
        End If
        Dim lines = entries.Select(AddressOf CommanderWindow.DeviceFailureLine).ToList()

        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim header As New TextBlock() With {.Text = DevicePlace.SanitizeText(headerText, lang), .TextWrapping = TextWrapping.Wrap,
                                            .Margin = New Thickness(0, 0, 0, 8), .Foreground = pal.TextPrimary}
        DockPanel.SetDock(header, Dock.Top)
        layout.Children.Add(header)

        Dim buttons As New List(Of Button)()
        If onRetry IsNot Nothing Then
            Dim retryBtn = MakeButton(ExchangeTexts.T("exch.folder.retry", lang), pal)
            System.Windows.Automation.AutomationProperties.SetAutomationId(retryBtn, "deviceFailure:retry")
            AddHandler retryBtn.Click, Sub()
                                           If w.IsVisible Then w.Close()
                                           onRetry.Invoke()
                                       End Sub
            buttons.Add(retryBtn)
        End If
        Dim closeBtn = MakeButton(CommanderText.T("info.close", lang), pal)
        closeBtn.IsCancel = True
        closeBtn.IsDefault = True
        buttons.Add(closeBtn)
        Dim row = ButtonRow(buttons.ToArray())
        row.Margin = New Thickness(0, 8, 0, 0)
        DockPanel.SetDock(row, Dock.Bottom)
        layout.Children.Add(row)

        Dim box As New TextBox() With {.Text = String.Join(Environment.NewLine, lines), .IsReadOnly = True,
                                       .VerticalScrollBarVisibility = ScrollBarVisibility.Auto, .HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
                                       .Background = pal.EditSurface, .Foreground = pal.EditText, .CaretBrush = pal.EditText, .BorderBrush = pal.Border}
        System.Windows.Automation.AutomationProperties.SetName(box, w.Title)
        System.Windows.Automation.AutomationProperties.SetAutomationId(box, "deviceFailure:list")
        layout.Children.Add(box)

        w.Content = layout
        AddHandler w.Loaded, Sub() box.Focus()
        Return w
    End Function
End Class

' A protected folder's PIN. Cancel is the default answer until something is typed; the PIN lives in the box and in
' this session's memory only, and nothing offers to remember it.
Public NotInheritable Class PinPrompt
    Public Shared Function Ask(owner As Window, name As String, lang As String, role As Func(Of String, Brush)) As String
        Dim w = MakeWindow(ExchangeTexts.T("exch.folder.pin.title", lang), role)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim label = String.Format(ExchangeTexts.T("exch.folder.pin.ask", lang), DevicePlace.SanitizeText(name, lang))
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 6), .MaxWidth = 520, .TextWrapping = TextWrapping.Wrap})
        Dim box As New PasswordBox() With {.MinWidth = 240, .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
                                           .BorderBrush = role("Accent")}
        System.Windows.Automation.AutomationProperties.SetName(box, label)
        stack.Children.Add(box)
        Dim open = MakeButton(ExchangeTexts.T("exch.folder.pin.open", lang), role)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        cancel.IsDefault = True
        AddHandler box.PasswordChanged, Sub()
                                            Dim typed = box.SecurePassword.Length > 0
                                            open.IsDefault = typed
                                            cancel.IsDefault = Not typed
                                        End Sub
        AddHandler open.Click, Sub() w.DialogResult = True
        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.FolderPinDialog, lang, role), open, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() box.Focus()
        Dim answered = w.ShowDialog()
        Dim pin = If(answered = True, box.Password, Nothing)
        box.Clear()
        Return pin
    End Function
End Class
