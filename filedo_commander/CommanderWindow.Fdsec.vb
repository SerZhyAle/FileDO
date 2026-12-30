Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Automation

' Secret containers in the panels (FILEDO-0446): Enter and Ctrl+PgDn on a ".fd-sec" file ask its password
' once and show what it holds, F3 and Enter on a file inside show a temporary copy, F5 unpacks into the other
' panel's folder, and everything that would change the container says it is sealed. A container stays open
' while a tab of this window stands in it; leaving it, closing the tab or the window forgets the password and
' removes every temporary copy.
Partial Public NotInheritable Class CommanderWindow

    ' The self-test answers the password question itself and runs the work in place.
    Friend Property SecretPassword As Func(Of String, String)
    Friend Property SecretInline As Boolean

    ' What the host shows about one temporary copy, for the self-test.
    Friend Property SecretShow As Action(Of String)

    ' Actions that would hand a path inside a container to Windows or another program, or write into it.
    Private Shared ReadOnly NotInContainer As String() = {
        "file.newText", "file.print", "file.properties", "folder.newFromCursor", "clip.copy", "app.console",
        "app.powershell", "menu.user", "panel.explorer", "app.openExplorer", "app.openTotalCommander"}

    ' A program is never started from a container (the reveal rule); a viewer may still show it.
    Private Shared ReadOnly Programs As String() = {
        "exe", "com", "bat", "cmd", "ps1", "vbs", "vbe", "js", "jse", "wsf", "wsh", "msi", "msp", "scr", "pif", "lnk",
        "hta", "jar", "reg", "cpl", "scf", "url"}

    Private Sub AttachSecretContainers()
        For Each host In {LeftHost, RightHost}
            AddHandler host.StateChanged, Sub() SweepSecrets()
        Next
        AddHandler Closed, Sub() CloseSecrets()
        Dim place = SecretPlace.Current
        Task.Run(Sub() place.SweepLeftovers())
    End Sub

    ' Closes every container no tab of this window stands in.
    Friend Sub SweepSecrets()
        Dim open = SecretPlace.Current.SessionsOf(Me)
        If open.Count = 0 Then Return
        Dim shown = LeftHost.State.Tabs.Concat(RightHost.State.Tabs).Select(Function(t) SecretPlace.ContainerOf(t.Folder)).
            Where(Function(c) c IsNot Nothing).ToList()
        For Each session In open
            If Not shown.Contains(session.Container, StringComparer.OrdinalIgnoreCase) Then SecretPlace.Current.Close(session)
        Next
    End Sub

    ' The window goes: every password is forgotten and the runs get a short time to remove their copies.
    Friend Sub CloseSecrets()
        Dim holders As New List(Of SecretHolder)()
        For Each session In SecretPlace.Current.SessionsOf(Me)
            holders.AddRange(session.Holders)
            SecretPlace.Current.Close(session)
        Next
        Dim watch = Stopwatch.StartNew()
        For Each h In holders
            h.Wait(3000 - CInt(Math.Min(3000, watch.ElapsedMilliseconds)))
        Next
    End Sub

    ' Enter or Ctrl+PgDn on a container: the password once, then its listing as a folder.
    Friend Function OpenSecretContainer(host As PanelHost, item As PanelItem) As Boolean
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) OrElse Places.IsInsideArchive(folder) OrElse SecretPlace.IsInside(folder) Then Return False
        Dim container = Path.Combine(folder, item.Name)
        If Not File.Exists(container) Then Return False
        If SecretPlace.Current.SessionOf(container, Me) IsNot Nothing Then
            host.NavigateTo(container)
            Return True
        End If
        Dim password = If(SecretPassword IsNot Nothing, SecretPassword.Invoke(container),
                          SecretPrompt.Ask(Me, item.Name, LanguageCode, AddressOf Role))
        If String.IsNullOrEmpty(password) Then Return True
        Dim work = Function()
                       Dim code = 0
                       Dim problem As String = Nothing
                       Dim session = SecretPlace.Current.Open(container, password, CancellationToken.None, code, problem)
                       Return Tuple.Create(session, code, problem)
                   End Function
        Dim finish = Sub(done As Tuple(Of SecretSession, Integer, String))
                         If done.Item1 Is Nothing Then
                             ShowNote(host, If(done.Item2 = SecretPlace.WrongOrNot, TT("sec.wrong"),
                                               If(done.Item2 = SecretPlace.Damaged, TT("sec.damaged"), TF("sec.failed", done.Item3))),
                                      tone:=PanelInfoTone.[Error])
                             Return
                         End If
                         ' The panel may have gone elsewhere while FileDO was reading.
                         If Not String.Equals(host.View.Folder, folder, StringComparison.OrdinalIgnoreCase) Then
                             done.Item1.Close()
                             Return
                         End If
                         SecretPlace.Current.Register(done.Item1, Me)
                         host.NavigateTo(container)
                     End Sub
        If SecretInline Then
            finish(work())
        Else
            Task.Run(work).ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() finish(t.Result)))
        End If
        Return True
    End Function

    Friend Function RefusedInContainer(action As CommanderAction, c As ActionContext) As Boolean
        If action Is Nothing Then Return False
        Dim here = SecretPlace.IsInside(c.Folder) AndAlso
                   (ChangesInPlace.Contains(action.Id) OrElse NotInContainer.Contains(action.Id))
        ' F5 into a container is answered by CopyWithContainer.
        Dim there = c.OtherHost IsNot Nothing AndAlso IntoOtherPanel.Contains(action.Id) AndAlso
                    Not action.Id.StartsWith("files.copy", StringComparison.Ordinal) AndAlso
                    Not action.Id.StartsWith("files.move", StringComparison.Ordinal) AndAlso
                    SecretPlace.IsInside(c.OtherHost.View.Folder)
        If Not here AndAlso Not there Then Return False
        ShowNote(If(c.Host, ActiveHost), TT("sec.sealed"))
        Return True
    End Function

    ' F3 / Enter / Shift+F3 / Alt+F3 / Alt+Shift+F4 on files inside a container: temporary copies,
    ' held until the viewer or the container closes.
    Friend Function OpenInContainer(c As ActionContext, viewer As String, Optional mode As CopyOpenMode = CopyOpenMode.DefaultEnter) As Boolean
        Dim container = SecretPlace.ContainerOf(c.Folder)
        If container Is Nothing Then Return False
        Dim names = TempCopyNames(c, mode)
        If names.Count = 0 Then Return True
        Dim host = If(c.Host, ActiveHost)
        Dim session = SecretPlace.Current.SessionOf(container, Me)
        If session Is Nothing Then
            ShowNote(host, TT("sec.closed"))
            Return True
        End If
        If mode = CopyOpenMode.DefaultEnter AndAlso String.IsNullOrWhiteSpace(viewer) AndAlso names.Any(Function(n) Programs.Contains(PanelItem.ExtensionOf(n).ToLowerInvariant())) Then
            ShowNote(host, TT("sec.noRun"))
            Return True
        End If
        Dim inner = Places.InnerOf(c.Folder, container)
        Dim entries = names.Select(Function(n) Places.EntryOf(inner, n)).ToList()
        Dim work = Function()
                       Dim problem As String = Nothing
                       Dim holder = SecretPlace.Current.CopyOut(session, entries, problem)
                       Return Tuple.Create(holder, problem)
                   End Function
        Dim finish = Sub(done As Tuple(Of SecretHolder, String))
                         If done.Item1 Is Nothing Then
                             ShowNote(host, TF("arc.copyFailed", done.Item2))
                             Return
                         End If
                         Dim remaining = entries.Count
                         Dim releaseOne As Action = Sub()
                                                        If Interlocked.Decrement(remaining) <= 0 Then done.Item1.Signal()
                                                    End Sub
                         For Each entry In entries
                             ShowSecretCopy(done.Item1, Path.Combine(done.Item1.Directory, entry.Replace("/"c, "\"c)), viewer, mode, releaseOne)
                         Next
                     End Sub
        If SecretInline Then
            finish(work())
        Else
            Task.Run(work).ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() finish(t.Result)))
        End If
        Return True
    End Function

    Private Sub ShowSecretCopy(holder As SecretHolder, copyPath As String, viewer As String,
                               Optional mode As CopyOpenMode = CopyOpenMode.DefaultEnter,
                               Optional releaseOne As Action = Nothing)
        If SecretShow IsNot Nothing Then
            SecretShow.Invoke(copyPath)
            Return
        End If
        Dim onDone = If(releaseOne, CType(Sub() holder.Signal(), Action))
        Dim plan = PlanTempCopy(copyPath, viewer, mode)
        If mode = CopyOpenMode.DefaultEnter Then
            Dim info = ViewerRouter.BuildProcessStartInfo(plan)
            If info Is Nothing Then
                onDone()
                Return
            End If
            Dim started = DateTime.UtcNow
            Try
                Dim shown = Process.Start(info)
                If shown Is Nothing Then Return
                ' A program that ends at once handed the file to a copy already running: it stays until the close.
                shown.EnableRaisingEvents = True
                AddHandler shown.Exited, Sub()
                                             If DateTime.UtcNow - started >= ArchiveViews.HandOffLimit Then onDone()
                                             shown.Dispose()
                                         End Sub
            Catch
                ShowNote(ActiveHost, String.Format(CommanderText.T("cmdline.failed", LanguageCode), Path.GetFileName(info.FileName)))
                onDone()
            End Try
        Else
            Dim started = DateTime.UtcNow
            LaunchViewerPlan(plan,
                             Sub(shown)
                                 If shown Is Nothing Then Return
                                 shown.EnableRaisingEvents = True
                                 AddHandler shown.Exited, Sub()
                                                              If DateTime.UtcNow - started >= ArchiveViews.HandOffLimit Then onDone()
                                                              shown.Dispose()
                                                          End Sub
                             End Sub,
                             onDone)
        End If
    End Sub

    ' F5 (and its Background and Queue keys) with a container on either side. False when none is involved.
    Friend Function CopyWithContainer(c As ActionContext, move As Boolean, place As JobPlace?) As Boolean
        Dim container = SecretPlace.ContainerOf(c.Folder)
        Dim other = If(OtherHost.View.Folder, "")
        If container Is Nothing AndAlso Not SecretPlace.IsInside(other) Then Return False
        Dim host = If(c.Host, ActiveHost)
        If move OrElse container Is Nothing Then
            ShowNote(host, TT("sec.sealed"))
            Return True
        End If
        Dim session = SecretPlace.Current.SessionOf(container, Me)
        If session Is Nothing Then
            ShowNote(host, TT("sec.closed"))
            Return True
        End If
        Dim names = c.Items.Select(Function(i) i.Name).ToList()
        If names.Count = 0 Then Return True
        Dim choice As JobChoice = Nothing
        Dim destination As String
        If place.HasValue Then
            destination = other
            choice = New JobChoice() With {.Place = place.Value}
        Else
            Dim answer = CopyMovePrompt.Ask(Me, TT("fkey.f5"), TF("dlg.copyTo", ItemsText(c.Paths)), other, False, SavedWay(),
                                            JobPlanner.QueueNames(UsedQueues()), LanguageCode, AddressOf Role, choice, SavedEnter())
            destination = DevicePlace.ResolveDestination(c.Folder, answer, other, LanguageCode)
        End If
        If destination Is Nothing OrElse choice Is Nothing Then Return True
        If Places.IsInsideArchive(destination) OrElse SecretPlace.IsInside(destination) OrElse
           NetworkDevices.IsDevicesPath(destination) OrElse AddonPlace.IsAddonPath(destination) OrElse DevicePlace.IsDevicePath(destination) OrElse DevicePlace.IsListPath(destination) Then
            ShowNote(host, TT("sec.toFolder"))
            Return True
        End If
        ' The password cannot wait in a queue: nothing that holds it is written down.
        If choice.Place = JobPlace.Queue Then ShowNote(host, TT("sec.noQueue"))
        UnpackContainer(session, Places.InnerOf(c.Folder, container), names, destination)
        Return True
    End Function

    ' One job on the strip. From the container's top FileDO writes straight into the folder; from a folder
    ' inside it into a staging folder there, and FileDO jobs move the items up (entries keep their paths).
    Friend Sub UnpackContainer(session As SecretSession, inner As String, names As List(Of String), destination As String)
        Dim entries = names.Select(Function(n) Places.EntryOf(inner, n)).ToList()
        Dim work = Function(token As CancellationToken) As SevenZipOutcome
                       Dim outcome As New SevenZipOutcome()
                       Dim target = If(inner.Length = 0, destination, NewStaging(destination))
                       Dim problem = SecretPlace.Current.Extract(session, entries, target, token)
                       outcome.Stopped = token.IsCancellationRequested
                       If problem IsNot Nothing Then outcome.Problem = TF("sec.failed", problem)
                       If inner.Length = 0 Then Return outcome
                       Dim written = names.Select(Function(n) Path.Combine(target, inner.Replace("/"c, "\"c), n)).
                           Where(Function(p) File.Exists(p) OrElse Directory.Exists(p)).ToList()
                       If outcome.Stopped OrElse written.Count = 0 Then
                           DropFolder(target)
                           Return outcome
                       End If
                       Dim plan As New RunPlan() With {.Kind = RunKind.Extract, .Destination = destination, .StopOnError = True}
                       plan.Sources.AddRange(written)
                       AddMoveSteps(plan, target, written, destination, False, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
                       outcome.Follow = plan
                       Return outcome
                   End Function
        Dim inline = SevenZipInline
        If SecretInline Then SevenZipInline = True
        Try
            StartSevenZipJob(TF("sec.run.extract", ItemsText(names), destination), session.Container, True, work, "fdsec")
        Finally
            SevenZipInline = inline
        End Try
    End Sub
End Class

' The password of one container. Cancel is the default answer until something is typed; the password lives in
' the PasswordBox (or its temporary reveal TextBox while shown) and in the open session only, and nothing offers
' to remember it. Both buffers are cleared when the dialog closes.
Public NotInheritable Class SecretPrompt
    Public Shared Function Ask(owner As Window, name As String, lang As String, role As Func(Of String, Brush),
                               Optional title As String = Nothing, Optional labelKey As String = "sec.dlg.password",
                               Optional openKey As String = "sec.dlg.open") As String
        Dim box As PasswordBox = Nothing
        Dim revealBox As TextBox = Nothing
        Dim toggle As Primitives.ToggleButton = Nothing
        Dim open As Button = Nothing
        Dim cancel As Button = Nothing
        Dim w = Build(owner, name, lang, role, box, revealBox, toggle, open, cancel, title, labelKey, openKey)
        Dim password As String = Nothing
        AddHandler open.Click, Sub()
                                   password = If(toggle.IsChecked.GetValueOrDefault(), revealBox.Text, box.Password)
                                   w.DialogResult = True
                               End Sub
        Dim answered = w.ShowDialog()
        ClearInputs(box, revealBox, toggle)
        Return If(answered = True, password, Nothing)
    End Function

    Friend Shared Function Build(owner As Window, name As String, lang As String, role As Func(Of String, Brush),
                                 ByRef box As PasswordBox, ByRef revealBox As TextBox,
                                 ByRef toggle As Primitives.ToggleButton, ByRef open As Button,
                                 ByRef cancel As Button, Optional title As String = Nothing,
                                 Optional labelKey As String = "sec.dlg.password",
                                 Optional openKey As String = "sec.dlg.open") As Window
        Dim w = MakeWindow(If(title, CommanderText.T("sec.dlg.title", lang)), role)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        Dim label = String.Format(CommanderText.T(labelKey, lang), name)
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = label, .Margin = New Thickness(0, 0, 0, 6), .MaxWidth = 520, .TextWrapping = TextWrapping.Wrap})

        Dim inputRow As New Grid()
        inputRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = New GridLength(1, GridUnitType.Star)})
        inputRow.ColumnDefinitions.Add(New ColumnDefinition() With {.Width = GridLength.Auto})

        box = New PasswordBox() With {.MinWidth = 360, .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
                                      .BorderBrush = role("Accent"), .VerticalContentAlignment = VerticalAlignment.Center}
        AutomationProperties.SetName(box, label)
        Grid.SetColumn(box, 0)
        inputRow.Children.Add(box)

        revealBox = New TextBox() With {.MinWidth = 360, .Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"),
                                        .BorderBrush = role("Accent"), .CaretBrush = role("TextPrimary"),
                                        .VerticalContentAlignment = VerticalAlignment.Center, .Visibility = Visibility.Collapsed,
                                        .IsUndoEnabled = False, .UndoLimit = 0}
        AutomationProperties.SetName(revealBox, label)
        Grid.SetColumn(revealBox, 0)
        inputRow.Children.Add(revealBox)

        Dim showLabel = CommanderText.T("sec.dlg.show", lang)
        Dim showTip = CommanderText.T("sec.dlg.showPassword", lang)
        toggle = New Primitives.ToggleButton() With {.Content = showLabel, .MinWidth = 64, .Margin = New Thickness(6, 0, 0, 0),
                                                     .Padding = New Thickness(10, 2, 10, 2), .Template = FlatButtons.Template,
                                                     .Background = role("Control"), .Foreground = role("TextPrimary"),
                                                     .BorderBrush = role("Border"), .BorderThickness = New Thickness(1),
                                                     .ToolTip = showTip}
        AutomationProperties.SetName(toggle, showTip)
        Grid.SetColumn(toggle, 1)
        inputRow.Children.Add(toggle)
        stack.Children.Add(inputRow)

        open = MakeButton(CommanderText.T(openKey, lang), role)
        cancel = MakeButton(CommanderText.T("hed.cancel", lang), role)
        cancel.IsCancel = True
        cancel.IsDefault = True

        Dim passwordBox = box
        Dim plainBox = revealBox
        Dim showToggle = toggle
        Dim openBtn = open
        Dim cancelBtn = cancel
        Dim syncing = False
        Dim closing = False

        Dim updateDefaults As Action = Sub()
                                           Dim typed = If(showToggle.IsChecked.GetValueOrDefault(),
                                                          plainBox.Text.Length > 0,
                                                          passwordBox.SecurePassword.Length > 0)
                                           openBtn.IsDefault = typed
                                           cancelBtn.IsDefault = Not typed
                                       End Sub
        AddHandler passwordBox.PasswordChanged, Sub()
                                                    If Not syncing Then
                                                        syncing = True
                                                        Try
                                                            plainBox.Text = passwordBox.Password
                                                        Finally
                                                            syncing = False
                                                        End Try
                                                    End If
                                                    updateDefaults()
                                                End Sub
        AddHandler plainBox.TextChanged, Sub()
                                             If Not syncing Then
                                                 syncing = True
                                                 Try
                                                     passwordBox.Password = plainBox.Text
                                                 Finally
                                                     syncing = False
                                                 End Try
                                             End If
                                             updateDefaults()
                                         End Sub
        Dim applyReveal As Action(Of Boolean) = Sub(show As Boolean)
                                                    syncing = True
                                                    Try
                                                        If show Then
                                                            plainBox.Text = passwordBox.Password
                                                            passwordBox.Visibility = Visibility.Collapsed
                                                            plainBox.Visibility = Visibility.Visible
                                                            plainBox.CaretIndex = plainBox.Text.Length
                                                        Else
                                                            passwordBox.Password = plainBox.Text
                                                            plainBox.Visibility = Visibility.Collapsed
                                                            passwordBox.Visibility = Visibility.Visible
                                                        End If
                                                    Finally
                                                        syncing = False
                                                    End Try
                                                    showToggle.Content = CommanderText.T(If(show, "sec.dlg.hide", "sec.dlg.show"), lang)
                                                    Dim tip = CommanderText.T(If(show, "sec.dlg.hidePassword", "sec.dlg.showPassword"), lang)
                                                    showToggle.ToolTip = tip
                                                    AutomationProperties.SetName(showToggle, tip)
                                                    showToggle.Background = role(If(show, "SurfaceSelected", "Control"))
                                                    showToggle.BorderBrush = role(If(show, "Accent", "Border"))
                                                    updateDefaults()
                                                    If Not closing AndAlso w.IsVisible Then
                                                        If show Then
                                                            plainBox.Focus()
                                                        Else
                                                            passwordBox.Focus()
                                                        End If
                                                    End If
                                                End Sub
        AddHandler showToggle.Checked, Sub() applyReveal(True)
        AddHandler showToggle.Unchecked, Sub() applyReveal(False)
        AddHandler w.Closed, Sub()
                                 closing = True
                                 ClearInputs(passwordBox, plainBox, showToggle)
                             End Sub

        stack.Children.Add(ButtonRow(CommanderHelp.DialogHelp(w, CommanderHelpContent.PasswordDialog, lang, role), open, cancel))
        w.Content = stack
        AddHandler w.Loaded, Sub() passwordBox.Focus()
        Return w
    End Function

    Friend Shared Sub ClearInputs(box As PasswordBox, revealBox As TextBox, toggle As Primitives.ToggleButton)
        box?.Clear()
        If revealBox IsNot Nothing Then
            revealBox.Text = ""
            revealBox.Clear()
            revealBox.Visibility = Visibility.Collapsed
        End If
        If box IsNot Nothing Then box.Visibility = Visibility.Visible
        If toggle IsNot Nothing Then toggle.IsChecked = False
    End Sub
End Class
