Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' A device folder can exchange items with the existing virtual providers using one stoppable job. Each item
' is staged independently, so a failed second leg never removes the source or publishes a partial item.
Friend Module DeviceBridge
    Friend Function IsVirtual(folder As String) As Boolean
        Return DevicePlace.IsDevicePath(folder) OrElse AddonPlace.IsAddonPath(folder) OrElse
               Places.IsInsideArchive(folder) OrElse SecretPlace.IsInside(folder) OrElse NetworkDevices.IsDevicesPath(folder)
    End Function

    Friend Function Refusal(source As String, target As String, move As Boolean) As String
        If String.IsNullOrEmpty(target) OrElse NetworkDevices.IsDevicesPath(source) OrElse NetworkDevices.IsDevicesPath(target) OrElse
           DevicePlace.IsListPath(source) OrElse DevicePlace.IsListPath(target) Then Return "exch.folder.copyFirst"
        If SecretPlace.IsInside(target) OrElse (move AndAlso SecretPlace.IsInside(source)) Then Return "sec.sealed"
        Dim archive = Places.ArchiveOf(target)
        If archive IsNot Nothing AndAlso Not Places.CanAddTo(archive) Then Return "arc.readOnly"
        If move AndAlso Places.IsInsideArchive(source) Then Return "arc.onlyAdded"
        If move AndAlso AddonPlace.IsAddonPath(source) Then Return "phone.copyOnly"
        Dim id As String = Nothing, inner As String = Nothing
        If AddonPlace.Split(target, id, inner) AndAlso Not inner.Contains("/"c) Then Return "phone.top"
        Return ""
    End Function

    Friend Function Copy(source As String, target As String, names As IList(Of String), move As Boolean,
                         openedContainer As SecretSession, report As DeviceTransfer, token As CancellationToken) As Boolean
        report.Total = names.Count
        Dim sourceId As String = Nothing, sourceInner As String = Nothing
        Dim targetId As String = Nothing, targetInner As String = Nothing
        Dim fromDevice = DevicePlace.Split(source, sourceId, sourceInner)
        Dim toDevice = DevicePlace.Split(target, targetId, targetInner)
        For i = 0 To names.Count - 1
            Dim name = names(i)
            If token.IsCancellationRequested Then
                report.Unfinished.AddRange(names.Skip(i))
                Return False
            End If
            Dim staging = Path.Combine(CommanderTemp.Root, "device-copy-" & Guid.NewGuid().ToString("N"))
            Dim holder As SecretHolder = Nothing
            Try
                DeviceTransfer.LocalName(name)
                If fromDevice AndAlso toDevice AndAlso sourceId = targetId Then
                    Dim itemPath = DevicePaths.Join(sourceInner, name)
                    If String.Equals(targetInner, sourceInner, StringComparison.OrdinalIgnoreCase) OrElse
                       String.Equals(targetInner, itemPath, StringComparison.OrdinalIgnoreCase) OrElse
                       targetInner.StartsWith(itemPath & "/", StringComparison.OrdinalIgnoreCase) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
                End If
                Directory.CreateDirectory(staging)
                Dim accepted As Boolean
                Dim received As Boolean = False
                If fromDevice Then
                    Dim download As New DeviceTransfer()
                    Follow(download, report)
                    accepted = download.CopyOut(sourceId, sourceInner, {name}, staging, move, token,
                        Function(local)
                            received = Receive(local, target, report, token)
                            Return received
                        End Function)
                    report.Problems.AddRange(download.Problems)
                    If download.Broke IsNot Nothing Then Throw download.Broke
                Else
                    Dim local As String
                    Dim addonId As String = Nothing, addonInner As String = Nothing
                    If AddonPlace.Split(source, addonId, addonInner) Then
                        Dim transfer As New AddonTransfer()
                        Follow(transfer, report)
                        If Not transfer.CopyOut(addonId, addonInner, {name}, staging, token) Then Throw New DeviceFailure(DeviceFailureKind.Failed)
                        local = Path.Combine(staging, name)
                    ElseIf openedContainer IsNot Nothing Then
                        Dim entry = Places.EntryOf(Places.InnerOf(source, openedContainer.Container), name)
                        Dim problem As String = Nothing
                        holder = SecretPlace.Current.CopyOut(openedContainer, {entry}, problem, token)
                        token.ThrowIfCancellationRequested()
                        If holder Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.Failed)
                        local = Path.Combine(holder.Directory, entry.Replace("/"c, "\"c))
                    Else
                        local = ArchivePlace.Current.CopyOut(source, name, staging, token)
                    End If
                    token.ThrowIfCancellationRequested()
                    accepted = Receive(local, target, report, token)
                    received = accepted
                End If
                If received Then
                    report.Done += 1
                    report.Copied.Add(name)
                End If
                If Not accepted Then
                    report.Unfinished.Add(name)
                End If
            Catch ex As OperationCanceledException When token.IsCancellationRequested
                report.Unfinished.AddRange(names.Skip(i))
                Return False
            Catch ex As DeviceFailure
                report.Problems.Add(name & ": " & ex.Words(Nothing))
                If ex.IsTransport OrElse ex.Kind = DeviceFailureKind.SignIn Then
                    report.Unfinished.AddRange(names.Skip(i))
                    Return False
                End If
                report.Unfinished.Add(name)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                report.Problems.Add(name & ": " & ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
                report.Unfinished.Add(name)
            Finally
                holder?.Signal()
                Try
                    If Directory.Exists(staging) Then Directory.Delete(staging, True)
                Catch ex As IOException
                    report.Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Failed)))
                Catch ex As UnauthorizedAccessException
                    report.Problems.Add(ExchangeTexts.T(DeviceFailure.TextKey(DeviceFailureKind.Denied)))
                End Try
            End Try
            report.Tick()
        Next
        Return report.Problems.Count = 0 AndAlso report.Unfinished.Count = 0
    End Function

    Private Sub Follow(transfer As DeviceTransfer, report As DeviceTransfer)
        Dim before = report.BytesDone
        AddHandler transfer.Progressed, Sub()
                                             report.BytesDone = before + transfer.BytesDone
                                             report.Tick()
                                         End Sub
    End Sub

    Private Sub Follow(transfer As AddonTransfer, report As DeviceTransfer)
        Dim before = report.BytesDone
        AddHandler transfer.Progressed, Sub()
                                             report.BytesDone = before + transfer.BytesDone
                                             report.Tick()
                                         End Sub
    End Sub

    Private Function Receive(local As String, target As String, report As DeviceTransfer, token As CancellationToken) As Boolean
        token.ThrowIfCancellationRequested()
        Dim id As String = Nothing, inner As String = Nothing
        If DevicePlace.Split(target, id, inner) Then
            Dim transfer As New DeviceTransfer()
            Follow(transfer, report)
            Dim ok = transfer.CopyIn({local}, id, inner, False, token)
            report.Problems.AddRange(transfer.Problems)
            If Not ok Then report.Copied.AddRange(transfer.Copied)
            If transfer.Broke IsNot Nothing Then Throw transfer.Broke
            Return ok
        End If
        Dim archive = Places.ArchiveOf(target)
        Dim listed = If(archive IsNot Nothing, ArchivePlace.Current.Read(target, token), AddonPlace.Read(target, token))
        If listed Is Nothing OrElse listed.ErrorCode <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Failed)
        Dim name = DeviceTransfer.FreeName(Path.GetFileName(local), Function(n) listed.Items.Any(Function(r) String.Equals(r.Name, n, StringComparison.OrdinalIgnoreCase)))
        If name <> Path.GetFileName(local) Then
            Dim renamed = Path.Combine(Path.GetDirectoryName(local), name)
            If Directory.Exists(local) Then Directory.Move(local, renamed) Else File.Move(local, renamed)
            local = renamed
        End If
        If archive Is Nothing Then
            If Not AddonPlace.Split(target, id, inner) Then Throw New DeviceFailure(DeviceFailureKind.Denied)
            Dim transfer As New AddonTransfer()
            Follow(transfer, report)
            Dim ok = transfer.CopyIn({local}, id, inner, token)
            report.Problems.AddRange(transfer.Problems)
            If Not ok Then report.Copied.AddRange(transfer.Copied)
            Return ok
        End If
        inner = Places.InnerOf(target, archive)
        If Places.IsZipName(archive) Then
            Dim cli = Places.FindCli()
            If cli Is Nothing Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            Dim plan = ArchivePlans.Add(archive, inner, {local})
            For Each step_ In plan.Steps
                Dim code = 0
                Dim answer = Places.RunFileDo(cli, step_.Concat({"--json", "nohist"}), token, TimeSpan.FromHours(12), code)
                If answer Is Nothing OrElse code <> 0 Then Throw New DeviceFailure(DeviceFailureKind.Failed)
            Next
            Return True
        End If
        If Directory.Exists(local) Then
            report.Problems.Add(CommanderText.T("arc.filesOnly"))
            Return False
        End If
        ' 7-Zip adds relative paths from a staging directory. Its own test checks the result before a move can delete anything.
        Dim work = Path.Combine(Path.GetDirectoryName(local), "archive-add-" & Guid.NewGuid().ToString("N"))
        Dim relative = Places.EntryOf(inner, name).Replace("/"c, "\"c)
        Dim placed = Path.Combine(work, relative)
        Directory.CreateDirectory(Path.GetDirectoryName(placed))
        If Directory.Exists(local) Then Directory.Move(local, placed) Else File.Move(local, placed)
        Dim add = SevenZip.Run(SevenZip.AddArgs(archive, SevenZip.NewList({relative})), token, SevenZip.JobLimit, work)
        Return add.Ok AndAlso SevenZip.Run(SevenZip.TestArgs(archive), token, SevenZip.JobLimit).Ok
    End Function
End Module
