Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading
Imports System.Threading.Tasks

' Window-level wiring for the four open add-on kinds (place, column, viewer, action)
' in FileDO Commander M7 (FILEDO-1532).
Partial Public Class CommanderWindow

    Private _addonsClosed As Boolean

    ' Test seams for headless self-tests (keeps --selftest window-free).
    Friend Property OnAddonActionFinishedForTest As Action(Of AddonActionResult)
    Friend Property AddonViewResultForTest As Action(Of AddonViewResult)

    Private Sub InitAddons()
        SyncAddonWiring()
        AddHandler AddonRegistry.Changed, AddressOf OnAddonRegistryChanged
    End Sub

    Private Sub CleanupAddonsOnClose()
        _addonsClosed = True
        RemoveHandler AddonRegistry.Changed, AddressOf OnAddonRegistryChanged
    End Sub

    Private Sub OnAddonRegistryChanged(sender As Object, e As EventArgs)
        If _addonsClosed Then Return
        If Dispatcher.CheckAccess() Then
            SyncAddonWiring()
        Else
            Dispatcher.BeginInvoke(Sub()
                                       If Not _addonsClosed Then SyncAddonWiring()
                                   End Sub)
        End If
    End Sub

    Friend Sub SyncAddonWiring()
        If ColumnRegistry IsNot Nothing Then
            AddonColumnSync.SyncRegistry(ColumnRegistry, AddressOf OnAddonColumnProblem)
        End If
        RefreshSearchColumnFields()
        RegisterAddonActions()
    End Sub

    Private Sub OnAddonColumnProblem(addonId As String, problem As String)
        If _addonsClosed OrElse String.IsNullOrWhiteSpace(problem) Then Return
        Dispatcher.BeginInvoke(Sub()
                                   If Not _addonsClosed Then ShowNote(ActiveHost, problem)
                               End Sub)
    End Sub

    Friend Sub RegisterAddonActions()
        Dim made As New List(Of CommanderAction)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each def In AddonRegistry.ByKind(AddonKind.Action).OrderBy(Function(d) d.Id, StringComparer.OrdinalIgnoreCase)
            If def.IsBuiltIn OrElse def.Actions Is Nothing Then Continue For
            Dim addonDef = def
            For Each decl In addonDef.Actions
                If decl Is Nothing OrElse String.IsNullOrWhiteSpace(decl.Id) Then Continue For
                Dim actionDecl = decl
                Dim cmdId = AddonActionWiring.CommandIdOf(addonDef.Id, actionDecl.Id)
                If Not seen.Add(cmdId) Then Continue For
                Dim act As New CommanderAction(cmdId, 1, ActionTarget.Panel, ActionRuns.OtherProgram) With {
                    .Title = Function(lang) actionDecl.Name & " (" & addonDef.Name & ")",
                    .CustomFit = Function(c) AddonMatcher.ActionFitsContext(actionDecl, c),
                    .Handler = Sub(c) RunAddonAction(addonDef, actionDecl, c)
                }
                made.Add(act)
            Next
        Next
        Actions.Replace(AddonActionWiring.ActionIdPrefix, made)
    End Sub

    Friend Function AddonMenuItems(context As ActionContext) As List(Of ShellMenuExtra)
        Dim raw As New List(Of Tuple(Of AddonDefinition, AddonActionDecl))()
        For Each def In AddonRegistry.ByKind(AddonKind.Action).OrderBy(Function(d) d.Id, StringComparer.OrdinalIgnoreCase)
            If def.IsBuiltIn OrElse def.Actions Is Nothing Then Continue For
            For Each decl In def.Actions
                If decl Is Nothing OrElse String.IsNullOrWhiteSpace(decl.Id) Then Continue For
                If AddonMatcher.ActionFitsContext(decl, context) Then
                    raw.Add(Tuple.Create(def, decl))
                End If
            Next
        Next
        Dim nameCounts As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)
        For Each pair In raw
            Dim n = If(pair.Item2.Name, "").Trim()
            If nameCounts.ContainsKey(n) Then nameCounts(n) += 1 Else nameCounts(n) = 1
        Next
        Dim items As New List(Of ShellMenuExtra)()
        For Each pair In raw
            Dim addonDef = pair.Item1
            Dim actionDecl = pair.Item2
            Dim label = If(actionDecl.Name, "").Trim()
            If nameCounts.ContainsKey(label) AndAlso nameCounts(label) > 1 Then
                label = label & " (" & addonDef.Name & ")"
            End If
            items.Add(New ShellMenuExtra With {
                .Text = label,
                .ActionId = AddonActionWiring.CommandIdOf(addonDef.Id, actionDecl.Id),
                .ProgramKey = addonDef.Id,
                .Run = Sub() RunAddonAction(addonDef, actionDecl, context)
            })
        Next
        Return items
    End Function

    Friend Sub RunAddonAction(def As AddonDefinition, decl As AddonActionDecl, c As ActionContext)
        Dim unused = RunAddonActionAsync(def, decl, c)
    End Sub

    Friend Function RunAddonActionAsync(def As AddonDefinition, decl As AddonActionDecl, c As ActionContext) As Task(Of AddonActionResult)
        Dim tcs As New TaskCompletionSource(Of AddonActionResult)(TaskCreationOptions.RunContinuationsAsynchronously)
        If def Is Nothing OrElse decl Is Nothing Then
            Dim failRes As New AddonActionResult() With {.Ok = False, .Problem = AddonTexts.T("addon.stopped", LanguageCode)}
            tcs.TrySetResult(failRes)
            Return tcs.Task
        End If
        Dim paths = If(c IsNot Nothing, c.Paths, New List(Of String)())
        Dim folder = If(c?.Folder, "")
        Dim targetHost = If(c?.Host, ActiveHost)
        Dim lang = LanguageCode
        Dim job As New StripJob() With {
            .RunId = "addon-act-" & Guid.NewGuid().ToString("N").Substring(0, 8),
            .Verb = "addon",
            .CardState = "running",
            .StartedAt = Feed.Clock.Invoke(),
            .Describe = def.Name & " - " & decl.Name,
            .Cancel = New CancellationTokenSource()
        }
        job.Args.Add(def.Id)
        Feed.AddLocal(job)
        RefreshStrip()
        Dim token = job.Cancel.Token
        Task.Run(Function() As AddonActionResult
                     Try
                         Return AddonActionWiring.Execute(def.Id, decl.Id, decl.Name, paths, folder, token, lang)
                     Catch
                         Return New AddonActionResult() With {
                             .Ok = False,
                             .AddonId = def.Id,
                             .AddonName = def.Name,
                             .ActionId = decl.Id,
                             .ActionName = decl.Name,
                             .Problem = String.Format(AddonTexts.T("addon.failed", lang), def.Name)
                         }
                     End Try
                 End Function).ContinueWith(
            Sub(t)
                Dim res = If(t.Status = TaskStatus.RanToCompletion AndAlso t.Result IsNot Nothing,
                             t.Result,
                             New AddonActionResult() With {
                                 .Ok = False,
                                 .AddonId = def.Id,
                                 .AddonName = def.Name,
                                 .ActionId = decl.Id,
                                 .ActionName = decl.Name,
                                 .Problem = String.Format(AddonTexts.T("addon.failed", lang), def.Name)
                             })
                Dim finishOnUi = Sub()
                                     job.CardState = "done"
                                     job.FinishedAt = Feed.Clock.Invoke()
                                     job.ExitCode = If(res.Ok AndAlso Not token.IsCancellationRequested, 0, 1)
                                     job.Verdict = If(token.IsCancellationRequested, "Stopped", If(res.Ok, "Done", "Failed"))
                                     If res.Ok Then
                                         Dim msg = If(Not String.IsNullOrWhiteSpace(res.Message),
                                                      res.Message,
                                                      String.Format(AddonTexts.T("addon.action.done", lang), decl.Name))
                                         ShowNote(targetHost, msg)
                                         If res.Refresh Then targetHost?.RereadKeepingMarks()
                                     Else
                                         If Not String.IsNullOrEmpty(res.Problem) Then job.Problems.Add(res.Problem)
                                         ShowNote(targetHost, res.Problem)
                                     End If
                                     RefreshStrip()
                                     OnAddonActionFinishedForTest?.Invoke(res)
                                     tcs.TrySetResult(res)
                                 End Sub
                If _addonsClosed OrElse Dispatcher.HasShutdownStarted OrElse Dispatcher.HasShutdownFinished Then
                    tcs.TrySetResult(res)
                    Return
                End If
                Dispatcher.BeginInvoke(finishOnUi)
            End Sub)
        Return tcs.Task
    End Function

    Friend Sub LaunchAddonViewer(plan As ViewerRoutePlan, onDone As Action)
        If plan Is Nothing Then
            onDone?.Invoke()
            Return
        End If
        Dim addonId = plan.AddonId
        Dim addonName = plan.AddonName
        Dim targetPath = plan.TargetPath
        Dim lang = LanguageCode
        Task.Run(Function() As AddonViewResult
                     Try
                         Return AddonViewerWiring.RequestView(addonId, targetPath, CancellationToken.None, lang)
                     Catch
                         Return New AddonViewResult() With {
                             .Ok = False,
                             .AddonId = addonId,
                             .AddonName = addonName,
                             .Problem = String.Format(AddonTexts.T("addon.failed", lang), If(String.IsNullOrWhiteSpace(addonName), addonId, addonName))
                         }
                     End Try
                 End Function).ContinueWith(
            Sub(t)
                Dim res = If(t.Status = TaskStatus.RanToCompletion AndAlso t.Result IsNot Nothing,
                             t.Result,
                             New AddonViewResult() With {
                                 .Ok = False,
                                 .AddonId = addonId,
                                 .AddonName = addonName,
                                 .Problem = String.Format(AddonTexts.T("addon.failed", lang), If(String.IsNullOrWhiteSpace(addonName), addonId, addonName))
                             })
                If _addonsClosed OrElse Dispatcher.HasShutdownStarted OrElse Dispatcher.HasShutdownFinished Then
                    onDone?.Invoke()
                    Return
                End If
                Dispatcher.BeginInvoke(
                    Sub()
                        AddonViewResultForTest?.Invoke(res)
                        If AddonViewResultForTest IsNot Nothing Then
                            If Not res.Ok Then ShowNote(ActiveHost, res.Problem)
                            onDone?.Invoke()
                            Return
                        End If
                        If res.Ok Then
                            Try
                                Dim win = TextViewerWindow.OpenText(Me, res.Title, res.Text, res.AddonName, lang, AddressOf Role)
                                If onDone IsNot Nothing Then AddHandler win.Closed, Sub() onDone.Invoke()
                            Catch
                                ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", lang), res.AddonName))
                                onDone?.Invoke()
                            End Try
                        Else
                            ShowNote(ActiveHost, res.Problem)
                            onDone?.Invoke()
                        End If
                    End Sub)
            End Sub)
    End Sub

End Class
