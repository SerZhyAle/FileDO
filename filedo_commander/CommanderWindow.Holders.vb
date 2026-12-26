Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Automation

' "Who uses this file?" and "Unblock downloaded files" (FILEDO-1074). Both are FileDO's own verbs
' ("holders", "unblock") read through --json. Nothing here ends a program, and no mark is removed before
' the person has seen the count and pressed Unblock.
Partial Public NotInheritable Class CommanderWindow

    Private Const HoldersPathLimit As Integer = 20
    Private Const UnblockLineLimit As Integer = 28000
    Private Const UnblockShown As Integer = 10

    Private _runHolders As Button
    Private _runRetry As Button
    Private _holderPaths As List(Of String)
    Private _retry As Action

    Private Sub AttachHolderActions()
        Attach("tool.holders", Sub(c) ShowHolders(c.Paths.ToList()))
        Attach("tool.unblock", Sub(c) UnblockDownloads(c))
    End Sub

    ' ---- the lock-error buttons of the run line ----------------------------------------------------

    Private Sub BuildHolderButtons()
        _runHolders = RunButton("hold.button")
        AddHandler _runHolders.Click, Sub() If _holderPaths IsNot Nothing Then ShowHolders(_holderPaths)
        _runRetry = RunButton("btn.retry")
        AddHandler _runRetry.Click, Sub() _retry?.Invoke()
        HideHolderOffer()
    End Sub

    Private Sub HideHolderOffer()
        _holderPaths = Nothing
        _retry = Nothing
        If _runHolders IsNot Nothing Then _runHolders.Visibility = Visibility.Collapsed
        If _runRetry IsNot Nothing Then _runRetry.Visibility = Visibility.Collapsed
    End Sub

    ' FileDO's and Windows' words for a sharing violation.
    Friend Shared Function SaysInUse(text As String) As Boolean
        If String.IsNullOrEmpty(text) Then Return False
        Return {"in use by another program", "used by another process", "sharing violation"}.
            Any(Function(p) text.Contains(p, StringComparison.OrdinalIgnoreCase))
    End Function

    ' A move, delete or rename that met a file in use gets the two buttons beside its verdict.
    Private Sub OfferHolders(record As RunRecord, sources As IList(Of String), problems As IEnumerable(Of String))
        If record Is Nothing OrElse sources Is Nothing Then Return
        If record.Kind <> RunKind.Move AndAlso record.Kind <> RunKind.Delete AndAlso
           record.Kind <> RunKind.DeleteNow AndAlso record.Kind <> RunKind.Rename Then Return
        If Not SaysInUse(record.Message) AndAlso Not (problems IsNot Nothing AndAlso problems.Any(AddressOf SaysInUse)) Then Return
        Dim left = sources.Where(Function(p) File.Exists(p) OrElse Directory.Exists(p)).ToList()
        If left.Count = 0 Then Return
        Dim kind = record.Kind
        Dim destination = record.Destination
        _holderPaths = left
        _retry = Sub()
                     Dim still = left.Where(Function(p) File.Exists(p) OrElse Directory.Exists(p)).ToList()
                     If still.Count = 0 Then Return
                     HideHolderOffer()
                     Select Case kind
                         Case RunKind.Move
                             StartJob(Function() RunPlanner.Move(still, destination), New JobChoice())
                         Case RunKind.Rename
                             RunPlanned(Function() RunPlanner.Rename(still(0), destination))
                         Case Else
                             ' The delete was already confirmed for these items.
                             StartJob(Function() RunPlanner.Delete(still, kind = RunKind.DeleteNow), New JobChoice())
                     End Select
                 End Sub
        _runHolders.Visibility = Visibility.Visible
        _runRetry.Visibility = Visibility.Visible
    End Sub

    ' ---- who uses this file -------------------------------------------------------------------------

    Private NotInheritable Class HoldersAnswer
        Public ReadOnly Rows As New List(Of String)()
        Public Incomplete As Boolean
        Public Folder As Boolean
    End Class

    Private Function AskHolders(exe As String, paths As List(Of String), token As CancellationToken) As HoldersAnswer
        Dim result As New HoldersAnswer() With {.Incomplete = paths.Count > HoldersPathLimit}
        Dim seen As New HashSet(Of String)()
        For Each target In paths.Take(HoldersPathLimit)
            result.Folder = result.Folder OrElse Directory.Exists(target)
            Dim code = 0
            Dim answer = Places.RunFileDo(exe, {"holders", target, "--json", "nohist"}, token, TimeSpan.FromMinutes(5), code)
            Dim data = TryCast(TryCast(answer, JsonObject)?("data"), JsonObject)
            Dim holders = TryCast(data?("holders"), JsonArray)
            If holders Is Nothing Then
                result.Incomplete = True
                Continue For
            End If
            If data("incomplete") IsNot Nothing AndAlso data("incomplete").GetValue(Of Boolean)() Then result.Incomplete = True
            For Each holder In holders.OfType(Of JsonObject)()
                Dim id = holder("pid")?.ToString()
                If seen.Add(id) Then result.Rows.Add(TF("hold.row", holder("name")?.ToString(), id))
            Next
        Next
        Return result
    End Function

    Friend Sub ShowHolders(paths As List(Of String))
        If paths Is Nothing OrElse paths.Count = 0 Then Return
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) Then
            ShowNote(ActiveHost, TT("sum.noFileDo"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim w = ChecksumWindow(TT("hold.button"))
        w.SizeToContent = SizeToContent.Height
        w.Width = Math.Min(520, SystemParameters.WorkArea.Width * 0.8)
        w.MaxHeight = SystemParameters.WorkArea.Height * 0.8
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        Dim body As New StackPanel() With {.Margin = New Thickness(12)}
        body.Children.Add(New TextBlock() With {.Text = ItemsText(paths), .TextWrapping = TextWrapping.Wrap, .FontWeight = FontWeights.Bold})
        Dim status As New TextBlock() With {.TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 8, 0, 4)}
        AutomationProperties.SetLiveSetting(status, AutomationLiveSetting.Polite)
        body.Children.Add(status)
        Dim list As New ListBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"), .MaxHeight = 260}
        AutomationProperties.SetName(list, TT("hold.button"))
        body.Children.Add(list)
        Dim refresh = MakeButton(TT("hold.refresh"), AddressOf Role)
        Dim copy = MakeButton(TT("hold.copy"), AddressOf Role)
        Dim close = MakeButton(TT("sum.close"), AddressOf Role)
        close.IsCancel = True
        body.Children.Add(ButtonRow(refresh, copy, close))
        w.Content = body
        Dim stopper As New CancellationTokenSource()
        Dim load As Action =
            Async Sub()
                refresh.IsEnabled = False
                copy.IsEnabled = False
                list.Items.Clear()
                status.Text = TT("hold.checking")
                Dim found As HoldersAnswer
                Try
                    Dim token = stopper.Token
                    found = Await Task.Run(Function() AskHolders(exe, paths, token))
                Catch
                    found = New HoldersAnswer() With {.Incomplete = True}
                End Try
                For Each row In found.Rows
                    list.Items.Add(row)
                Next
                Dim said = If(found.Rows.Count > 0, TF("hold.found", found.Rows.Count),
                              TT(If(found.Incomplete, "hold.unverified", "hold.nothing")))
                If found.Rows.Count > 0 AndAlso found.Incomplete Then said &= Environment.NewLine & TT("hold.partial")
                If found.Folder Then said &= Environment.NewLine & TT("hold.folder")
                status.Text = said
                refresh.IsEnabled = True
                copy.IsEnabled = found.Rows.Count > 0
            End Sub
        AddHandler refresh.Click, Sub() load()
        AddHandler copy.Click, Sub()
                                   Try
                                       Clipboard.SetText(String.Join(Environment.NewLine, list.Items.Cast(Of String)()))
                                   Catch
                                   End Try
                               End Sub
        AddHandler close.Click, Sub() w.Close()
        AddHandler w.Closed, Sub() stopper.Cancel()
        w.Show()
        load()
    End Sub

    ' ---- unblock downloaded files --------------------------------------------------------------------

    ' Paths split so that no command line passes Windows' length limit.
    Friend Shared Function UnblockBatches(paths As IEnumerable(Of String)) As List(Of List(Of String))
        Dim batches As New List(Of List(Of String))()
        Dim length = 0
        For Each p In paths
            Dim cost = p.Length + 3
            If batches.Count = 0 OrElse length + cost > UnblockLineLimit Then
                batches.Add(New List(Of String)())
                length = 0
            End If
            batches(batches.Count - 1).Add(p)
            length += cost
        Next
        Return batches
    End Function

    Private Sub UnblockDownloads(c As ActionContext)
        Dim paths = c.Paths.ToList()
        If paths.Count = 0 Then Return
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) Then
            ShowNote(If(c.Host, ActiveHost), TT("sum.noFileDo"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim what = ItemsText(paths)
        StartSevenZipJob(TF("unb.scan", what), paths(0), True,
            Function(token)
                Dim marked As New List(Of String)()
                Dim skipped = 0
                For Each batch In UnblockBatches(paths)
                    Dim code = 0
                    Dim command = New String() {"unblock", "--recurse", "--dry-run", "--json", "nohist"}.Concat(batch)
                    Dim answer = Places.RunFileDo(exe, command, token, TimeSpan.FromHours(2), code)
                    If token.IsCancellationRequested Then Return New SevenZipOutcome() With {.Stopped = True}
                    Dim planned = TryCast(TryCast(TryCast(answer, JsonObject)?("data"), JsonObject)?("planned"), JsonArray)
                    If planned Is Nothing Then
                        Return New SevenZipOutcome() With {.Problem = TF("unb.failed", Places.ProblemOf(answer, code))}
                    End If
                    marked.AddRange(planned.Select(Function(n) n.ToString()))
                    ' A file whose mark could not be read is left as it is and counted as skipped.
                    Dim items = TryCast(TryCast(answer, JsonObject)?("items"), JsonArray)
                    If items IsNot Nothing Then skipped += items.OfType(Of JsonObject)().Where(Function(i) i("kind")?.ToString() = "failed").Count()
                Next
                If marked.Count = 0 Then
                    Return New SevenZipOutcome() With {.Note = If(skipped = 0, TT("unb.none"), TF("unb.done", 0, skipped))}
                End If
                Return New SevenZipOutcome() With {.Done = Sub() If ConfirmUnblock(marked) Then RemoveMarks(exe, what, marked, skipped)}
            End Function, "unblock")
    End Sub

    Private Function ConfirmUnblock(marked As List(Of String)) As Boolean
        Dim w = ChecksumWindow(Actions.Find("tool.unblock").Name(LanguageCode))
        Dim body As New StackPanel() With {.Margin = New Thickness(12), .MaxWidth = 640}
        body.Children.Add(New TextBlock() With {.Text = TF("unb.ask", marked.Count), .TextWrapping = TextWrapping.Wrap,
                                                .Margin = New Thickness(0, 0, 0, 8)})
        For Each p In marked.Take(UnblockShown)
            body.Children.Add(New TextBlock() With {.Text = p, .TextTrimming = TextTrimming.CharacterEllipsis})
        Next
        If marked.Count > UnblockShown Then body.Children.Add(New TextBlock() With {.Text = TF("unb.more", marked.Count - UnblockShown)})
        Dim yes = MakeButton(TT("unb.yes"), AddressOf Role)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", LanguageCode), AddressOf Role)
        cancel.IsCancel = True
        AddHandler yes.Click, Sub() w.DialogResult = True
        body.Children.Add(ButtonRow(yes, cancel))
        w.Content = body
        Return w.ShowDialog().GetValueOrDefault()
    End Function

    ' Removes the marks of exactly the files that were shown and confirmed.
    Private Sub RemoveMarks(exe As String, what As String, marked As List(Of String), skipped As Integer)
        StartSevenZipJob(TF("unb.run", what), marked(0), False,
            Function(token)
                Dim done = 0
                Dim problem As String = Nothing
                For Each batch In UnblockBatches(marked)
                    Dim code = 0
                    Dim command = New String() {"unblock", "--json"}.Concat(batch)
                    Dim answer = Places.RunFileDo(exe, command, token, TimeSpan.FromHours(2), code)
                    If token.IsCancellationRequested Then Return New SevenZipOutcome() With {.Stopped = True}
                    Dim changed = TryCast(TryCast(answer, JsonObject)?("numbers"), JsonObject)?("changedItems")
                    If changed IsNot Nothing Then done += changed.GetValue(Of Integer)()
                    If code <> 0 Then problem = Places.ProblemOf(answer, code)
                Next
                Dim said = TF("unb.done", done, marked.Count - done + skipped)
                If problem IsNot Nothing Then Return New SevenZipOutcome() With {.Problem = said & " " & TF("unb.failed", problem)}
                Return New SevenZipOutcome() With {.Note = said}
            End Function, "unblock")
    End Sub

End Class
