Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows

' The phone add-on in the window (FILEDO-0450): its phones on the drive bar, F5 out of and into a phone as
' one job each with byte progress, F8 on the phone after the usual question, and one plain line for the
' changes a phone does not take here (move, rename, edit). F3 gets a temporary copy through VirtualItems
' (AddonPlace, FILEDO-0449). Messages stay in the panel that shows the phone.
Partial Public Class CommanderWindow

    Private Shared ReadOnly OnPhoneDeletes As New HashSet(Of String)(StringComparer.Ordinal) From {
        "files.delete", "files.deleteNow", "files.deleteCursor"}

    ' The drive bar's phone entries, asked of the add-on within a short limit (off the window's thread).
    Friend Shared Function PhoneDrives() As List(Of DriveEntry)
        Dim result As New List(Of DriveEntry)()
        Dim names = PhoneAddon.Devices(TimeSpan.FromSeconds(5))
        If names Is Nothing Then Return result
        For Each n In names
            result.Add(New DriveEntry(AddonPlace.PathOf(PhoneAddon.AddonId, n), DriveType.Unknown) With {
                .Label = n, .Caption = n, .Ready = True, .KindText = "phone.drive"})
        Next
        Return result
    End Function

    ' F8 on a phone runs as a job after the question; other in-place changes answer with one line.
    Friend Function RefusedOnAddon(action As CommanderAction, c As ActionContext) As Boolean
        If action Is Nothing OrElse Not AddonPlace.IsAddonPath(c.Folder) Then Return False
        If OnPhoneDeletes.Contains(action.Id) Then
            DeleteOnAddon(c)
            Return True
        End If
        If Not ChangesInPlace.Contains(action.Id) Then Return False
        ShowNote(If(c.Host, ActiveHost), TT("phone.copyOnly"))
        Return True
    End Function

    Private Sub DeleteOnAddon(c As ActionContext)
        Dim id As String = Nothing, inner As String = Nothing
        If Not AddonPlace.Split(c.Folder, id, inner) Then Return
        Dim names = c.Items.Where(Function(i) Not i.IsParent).Select(Function(i) i.Name).ToList()
        If names.Count = 0 Then Return
        Dim isPhone = String.Equals(id, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase)
        If isPhone AndAlso Not inner.Contains("/"c) Then
            ShowNote(If(c.Host, ActiveHost), TT("phone.copyOnly"))
            Return
        End If
        Dim targetHost = AddonRegistry.HostOf(id)
        If targetHost Is Nothing Then
            ShowNote(If(c.Host, ActiveHost), AddonTexts.T("addon.stopped", LanguageCode))
            Return
        End If
        If Not targetHost.Definition.PlaceWritable Then
            ShowNote(If(c.Host, ActiveHost), String.Format(AddonTexts.T("addon.placeReadOnly", LanguageCode), targetHost.Definition.Name))
            Return
        End If
        Dim what = ItemsText(names)
        If Not ConfirmPrompt.Ask(Me, TT("fkey.f8"), TF("phone.ask.delete", what), TT("fkey.f8"), LanguageCode, AddressOf Role,
                                 helpSurface:=CommanderHelpContent.Delete, confirmIsDefault:=True) Then Return
        Dim host = c.Host
        StartAddonJob(TF("phone.run.delete", what), c.Folder,
            Function(job, token)
                Dim addon = AddonRegistry.HostOf(id)
                If addon Is Nothing Then Return AddonTexts.T("addon.stopped", LanguageCode)
                Dim failed As New List(Of String)()
                For Each n In names
                    If token.IsCancellationRequested Then Exit For
                    Dim reply = addon.Request("delete", New Dictionary(Of String, String) From {{"path", Places.EntryOf(inner, n)}},
                                              addon.EffectiveLimit(), Nothing, token)
                    If Not reply.Ok Then failed.Add(n & ": " & reply.Problem)
                Next
                Return If(failed.Count = 0, Nothing, String.Join("; ", failed))
            End Function, host)
    End Sub

    ' F5 with a phone on either side: one transfer job; F6 and phone-to-phone answer with one line.
    Friend Function CopyWithAddon(c As ActionContext, move As Boolean, place As JobPlace?) As Boolean
        Dim other = If(OtherHost.View.Folder, "")
        Dim fromAddon = AddonPlace.IsAddonPath(c.Folder)
        If Not fromAddon AndAlso Not AddonPlace.IsAddonPath(other) Then Return False
        Dim host = If(c.Host, ActiveHost)
        If move Then
            ShowNote(host, TT("phone.copyOnly"))
            Return True
        End If
        Dim names = c.Items.Where(Function(i) Not i.IsParent).Select(Function(i) i.Name).ToList()
        If names.Count = 0 Then Return True
        Dim choice As JobChoice = Nothing
        Dim destination As String
        If place.HasValue Then
            destination = other
            choice = New JobChoice() With {.Place = place.Value}
        Else
            Dim answer = CopyMovePrompt.Ask(Me, TT("fkey.f5"), TF("dlg.copyTo", ItemsText(names)), other, False, SavedWay(),
                                            JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role, choice, SavedEnter())
            destination = DevicePlace.ResolveDestination(c.Folder, answer, other, LanguageCode)
        End If
        If destination Is Nothing OrElse choice Is Nothing Then Return True
        Dim toAddon = AddonPlace.IsAddonPath(destination)
        If fromAddon = toAddon Then
            ShowNote(host, TT("phone.copyOnly"))
            Return True
        End If
        If fromAddon Then
            Dim id As String = Nothing, inner As String = Nothing
            AddonPlace.Split(c.Folder, id, inner)
            Dim target = destination
            StartAddonJob(TF("phone.run.out", ItemsText(names), DevicePlace.DisplayPath(target, LanguageCode)), c.Folder,
                Function(job, token)
                    Dim transfer As New AddonTransfer()
                    Watch(job, transfer)
                    Directory.CreateDirectory(target)
                    transfer.CopyOut(id, inner, names, target, token)
                    Return Summary(transfer, token)
                End Function, OtherHost, released:=ReleaseSourceMarks(c.Paths))
            Return True
        End If
        Dim toId As String = Nothing, toInner As String = Nothing
        AddonPlace.Split(destination, toId, toInner)
        If String.Equals(toId, PhoneAddon.AddonId, StringComparison.OrdinalIgnoreCase) AndAlso Not toInner.Contains("/"c) Then
            ShowNote(host, TT("phone.top"))
            Return True
        End If
        Dim toHost = AddonRegistry.HostOf(toId)
        If toHost Is Nothing Then
            ShowNote(host, AddonTexts.T("addon.stopped", LanguageCode))
            Return True
        End If
        If Not toHost.Definition.PlaceWritable Then
            ShowNote(host, String.Format(AddonTexts.T("addon.placeReadOnly", LanguageCode), toHost.Definition.Name))
            Return True
        End If
        Dim sources = names.Select(Function(n) Path.Combine(c.Folder, n)).ToList()
        StartAddonJob(TF("phone.run.in", ItemsText(names), DevicePlace.DisplayPath(destination, LanguageCode)), destination,
            Function(job, token)
                Dim transfer As New AddonTransfer()
                Watch(job, transfer)
                transfer.CopyIn(sources, toId, toInner, token)
                Return Summary(transfer, token)
            End Function, OtherHost, released:=ReleaseSourceMarks(c.Paths))
        Return True
    End Function

    ' The job line follows the transfer's files and bytes.
    Private Sub Watch(job As StripJob, transfer As AddonTransfer)
        Dim lastPaint = DateTime.MinValue
        AddHandler transfer.Progressed,
            Sub()
                job.DoneItems = transfer.Done
                job.TotalItems = transfer.Total
                job.DoneBytes = transfer.BytesDone
                job.TotalBytes = transfer.BytesTotal
                job.Percent = If(transfer.Total = 0, -1, CInt(100L * transfer.Done \ transfer.Total))
                If (DateTime.UtcNow - lastPaint).TotalMilliseconds < 250 Then Return
                lastPaint = DateTime.UtcNow
                Dispatcher.BeginInvoke(Sub() RefreshStrip())
            End Sub
    End Sub

    ' Nothing when everything came through; else the words naming what was copied and what was not.
    Friend Function Summary(transfer As AddonTransfer, token As CancellationToken) As String
        If transfer.Problems.Count = 0 AndAlso transfer.Done = transfer.Total Then Return Nothing
        If token.IsCancellationRequested AndAlso transfer.Problems.Count = 0 Then Return Nothing
        Dim copied = If(transfer.Copied.Count = 0, "-", String.Join(", ", transfer.Copied.Take(20)) & If(transfer.Copied.Count > 20, " ..", ""))
        Dim missed = If(transfer.Problems.Count = 0, "-", String.Join("; ", transfer.Problems.Take(5)) & If(transfer.Problems.Count > 5, " ..", ""))
        Return TF("phone.partial", transfer.Done, transfer.Total, copied, missed)
    End Function

    ' One add-on job on the strip, off the window's thread; the panel showing the result is read again.
    ' FILEDO-0453: sending to a device runs here too, with its own verb and words for a job that went well.
    Private Function StartAddonJob(what As String, place As String, work As Func(Of StripJob, CancellationToken, String), reread As PanelHost,
                              Optional verb As String = "phone", Optional done As Func(Of String) = Nothing,
                              Optional released As List(Of String) = Nothing,
                              Optional onProblem As Action(Of PanelHost, String) = Nothing) As StripJob
        Dim job As New StripJob() With {.RunId = "addon-" & Guid.NewGuid().ToString("N").Substring(0, 8), .Verb = verb,
                                        .CardState = "running", .StartedAt = Feed.Clock.Invoke(), .Describe = DevicePlace.SanitizeText(what, LanguageCode),
                                        .Cancel = New CancellationTokenSource()}
        job.Args.Add(place)
        Feed.AddLocal(job)
        RefreshStrip()
        Dim token = job.Cancel.Token
        Task.Run(Function() As String
                     Try
                         Return work(job, token)
                     Catch ex As Exception
                         Return ex.Message
                     End Try
                 End Function).ContinueWith(
            Sub(t) Dispatcher.BeginInvoke(
                Sub()
                    Dim problem = t.Result
                    job.CardState = "done"
                    job.TransferPhase = ""
                    job.FinishedAt = Feed.Clock.Invoke()
                    job.ExitCode = If(problem Is Nothing AndAlso Not token.IsCancellationRequested, 0, 1)
                    job.Verdict = If(token.IsCancellationRequested, "Stopped", If(problem Is Nothing, "Done", "Failed"))
                    If job.ExitCode = 0 Then
                        job.Percent = 100
                        job.SecondsLeft = 0
                        If job.TotalBytes > 0 Then job.DoneBytes = job.TotalBytes
                        If job.TotalItems > 0 Then job.DoneItems = job.TotalItems
                    End If
                    If problem IsNot Nothing Then
                        Dim shownProblem = DevicePlace.SanitizeText(problem, LanguageCode)
                        job.Problems.Add(shownProblem)
                        If onProblem IsNot Nothing Then
                            onProblem(ActiveHost, shownProblem)
                        Else
                            ShowNote(ActiveHost, shownProblem)
                        End If
                    ElseIf done IsNot Nothing AndAlso Not token.IsCancellationRequested Then
                        Dim words = done()
                        If Not String.IsNullOrEmpty(words) Then ShowNote(ActiveHost, DevicePlace.SanitizeText(words, LanguageCode))
                    End If
                    ' FILEDO-1615: a transfer does not say what it left behind, so a failed or stopped copy marks all again.
                    If released IsNot Nothing AndAlso job.ExitCode <> 0 Then SetSourceMarks(released, True)
                    reread?.Reread()
                    RefreshStrip()
                End Sub))
        Return job
    End Function
End Class
