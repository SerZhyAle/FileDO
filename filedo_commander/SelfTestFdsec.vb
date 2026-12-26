Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Windows.Threading

' Secret containers in the panels in filedo_commander.exe --selftest (FILEDO-0446). The container is made by
' "filedo secure" in the scratch folder; FileDO's temporary folders go to a scratch root, so "nothing is left"
' is a count of that root. The window opens the container with one password question, unpacks two items to the
' other panel, shows a third, forgets everything on leaving, asks again, refuses a wrong password with the one
' message and clears what an abandoned (crashed) run holds.
Friend Module SelfTestSecrets

    Private Const Password As String = "selftest-secret"
    Private Const MakeVariable As String = "FILEDO_SELFTEST_PW"
    Private Const RootVariable As String = "FILEDO_FDSEC_REVEAL_ROOT"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "secrets")
        Directory.CreateDirectory(folder)
        CheckStatic(folder)
        Dim exe = Places.FindCli()
        If exe Is Nothing Then
            Check("sec:filedo-found", False, "no filedo.exe: set FILEDO_CLI or put FileDO beside Commander")
            Return
        End If
        Dim reveal = Path.Combine(folder, "reveal")
        Dim savedRoot = Environment.GetEnvironmentVariable(RootVariable)
        Dim savedCli = SecretPlace.Current.FileDoCli
        Dim savedFolder = SecretPlace.Current.Folder
        Try
            Environment.SetEnvironmentVariable(RootVariable, reveal)
            SecretPlace.Current.FileDoCli = exe
            SecretPlace.Current.Folder = Path.Combine(folder, "runs")
            CheckWithFileDo(folder, exe, reveal)
        Finally
            Environment.SetEnvironmentVariable(RootVariable, savedRoot)
            SecretPlace.Current.FileDoCli = savedCli
            SecretPlace.Current.Folder = savedFolder
        End Try
    End Sub

    Private Sub CheckStatic(folder As String)
        Dim box = Path.Combine(folder, "static.fd-sec")
        File.WriteAllText(box, "not read in this row")
        Check("sec:path-form", SecretPlace.ContainerOf(Path.Combine(box, "a", "b")) = box AndAlso SecretPlace.ContainerOf(box) = box AndAlso
              SecretPlace.ContainerOf(folder) Is Nothing)
        Dim history As New FolderHistory()
        history.Add(Path.Combine(box, "sealed name"))
        history.Add(box)
        Check("sec:inner-names-not-written", history.Items.Count = 0 AndAlso SecretPlace.Persisted(Path.Combine(box, "sealed name")) = folder AndAlso
              Not New PanelTab(Path.Combine(box, "sealed name")).ToJson().ToJsonString().Contains("sealed") AndAlso
              SecretPlace.Persisted(folder) = folder)
        Check("sec:not-watched", Not FolderWatch.ShouldWatch(box, "always", ""))
        Check("sec:texts-five-languages", SecretTexts.Missing().Count = 0, String.Join(", ", SecretTexts.Missing()))
        CheckPromptAndNoticeTint()
    End Sub

    Private Sub CheckPromptAndNoticeTint()
        Dim languages = {"en", "ru", "uk", "de", "fr"}
        Dim missingToggleTexts = languages.Where(Function(lang)
                                                     Return String.IsNullOrWhiteSpace(CommanderText.T("sec.dlg.show", lang)) OrElse
                                                            String.IsNullOrWhiteSpace(CommanderText.T("sec.dlg.hide", lang)) OrElse
                                                            String.IsNullOrWhiteSpace(CommanderText.T("sec.dlg.showPassword", lang)) OrElse
                                                            String.IsNullOrWhiteSpace(CommanderText.T("sec.dlg.hidePassword", lang))
                                                 End Function).ToList()
        Check("sec:prompt-toggle-texts", missingToggleTexts.Count = 0, String.Join(", ", missingToggleTexts))

        For Each isDark In {False, True}
            Dim palette = ThemePalette.Build(isDark, False)
            Dim role As Func(Of String, Brush) = Function(name)
                                                     Dim c As Color
                                                     If palette.TryGetColor(name, c) Then Return ThemePalette.FrozenBrush(c)
                                                     Return ThemePalette.FallbackBrush(name)
                                                 End Function
            Dim mode = If(isDark, "dark", "light")
            Dim box As PasswordBox = Nothing
            Dim revealBox As TextBox = Nothing
            Dim toggle As Primitives.ToggleButton = Nothing
            Dim openBtn As Button = Nothing
            Dim cancelBtn As Button = Nothing
            Dim prompt = SecretPrompt.Build(Nothing, "sample.fd-sec", "en", role, box, revealBox, toggle, openBtn, cancelBtn)
            Try
                Dim initialOk = box.Visibility = Visibility.Visible AndAlso
                                revealBox.Visibility = Visibility.Collapsed AndAlso
                                Not revealBox.IsUndoEnabled AndAlso
                                Not toggle.IsChecked.GetValueOrDefault() AndAlso
                                toggle.Template Is FlatButtons.Template AndAlso
                                Equals(toggle.Content, CommanderText.T("sec.dlg.show", "en")) AndAlso
                                cancelBtn.IsDefault AndAlso Not openBtn.IsDefault AndAlso
                                ThemePalette.BrushMatchesRole(toggle.Background, isDark, "Control") AndAlso
                                ThemePalette.BrushMatchesRole(toggle.BorderBrush, isDark, "Border")
                Check("sec:prompt-initial-" & mode, initialOk)

                box.Password = "long-passphrase"
                Dim typedOk = revealBox.Text = "long-passphrase" AndAlso openBtn.IsDefault AndAlso Not cancelBtn.IsDefault
                Check("sec:prompt-masked-typed-" & mode, typedOk)

                toggle.IsChecked = True
                Dim shownOk = box.Visibility = Visibility.Collapsed AndAlso
                              revealBox.Visibility = Visibility.Visible AndAlso
                              revealBox.Text = "long-passphrase" AndAlso
                              Equals(toggle.Content, CommanderText.T("sec.dlg.hide", "en")) AndAlso
                              System.Windows.Automation.AutomationProperties.GetName(toggle) = CommanderText.T("sec.dlg.hidePassword", "en") AndAlso
                              ThemePalette.BrushMatchesRole(toggle.Background, isDark, "SurfaceSelected") AndAlso
                              ThemePalette.BrushMatchesRole(toggle.BorderBrush, isDark, "Accent") AndAlso
                              openBtn.IsDefault AndAlso Not cancelBtn.IsDefault
                Check("sec:prompt-revealed-" & mode, shownOk)

                revealBox.Text = "edited-passphrase"
                Dim syncedBackOk = box.Password = "edited-passphrase" AndAlso openBtn.IsDefault AndAlso Not cancelBtn.IsDefault
                Check("sec:prompt-reveal-sync-" & mode, syncedBackOk)

                revealBox.Text = ""
                Dim clearedDefaultOk = box.Password = "" AndAlso cancelBtn.IsDefault AndAlso Not openBtn.IsDefault
                Check("sec:prompt-empty-restores-cancel-" & mode, clearedDefaultOk)

                toggle.IsChecked = True
                revealBox.Text = "to-be-cleared"
                SecretPrompt.ClearInputs(box, revealBox, toggle)
                Dim clearedOk = box.Password.Length = 0 AndAlso
                                revealBox.Text.Length = 0 AndAlso
                                box.Visibility = Visibility.Visible AndAlso
                                revealBox.Visibility = Visibility.Collapsed AndAlso
                                Not toggle.IsChecked.GetValueOrDefault() AndAlso
                                Equals(toggle.Content, CommanderText.T("sec.dlg.show", "en")) AndAlso
                                ThemePalette.BrushMatchesRole(toggle.Background, isDark, "Control") AndAlso
                                cancelBtn.IsDefault AndAlso Not openBtn.IsDefault
                Check("sec:prompt-clear-inputs-" & mode, clearedOk)
            Finally
                prompt.Close()
            End Try

            Dim host As New PanelHost(role, "en", "panel.left", New PanelState())
            host.SetInfoTone(PanelInfoTone.[Error])
            Dim errorOk = host.InfoTone = PanelInfoTone.[Error] AndAlso
                          ThemePalette.BrushMatchesRole(host.InfoStrip.Background, isDark, "DangerTint") AndAlso
                          ThemePalette.BrushMatchesRole(host.InfoStrip.BorderBrush, isDark, "Danger") AndAlso
                          ThemePalette.BrushMatchesRole(host.InfoText.Foreground, isDark, "TextPrimary") AndAlso
                          Not ThemePalette.BrushMatchesRole(host.InfoStrip.Background, isDark, "SurfaceSelected")
            host.SetInfoTone(PanelInfoTone.Warning)
            Dim warnOk = host.InfoTone = PanelInfoTone.Warning AndAlso
                         ThemePalette.BrushMatchesRole(host.InfoStrip.Background, isDark, "WarningTint") AndAlso
                         ThemePalette.BrushMatchesRole(host.InfoStrip.BorderBrush, isDark, "Warning") AndAlso
                         ThemePalette.BrushMatchesRole(host.InfoText.Foreground, isDark, "TextPrimary")
            host.HideInfo()
            Dim resetOk = host.InfoTone = PanelInfoTone.Normal AndAlso
                          ThemePalette.BrushMatchesRole(host.InfoStrip.Background, isDark, "SurfaceSelected") AndAlso
                          ThemePalette.BrushMatchesRole(host.InfoStrip.BorderBrush, isDark, "Border")
            Check("sec:notice-tone-" & mode, errorOk AndAlso warnOk AndAlso resetOk,
                  $"err={errorOk} warn={warnOk} reset={resetOk} bg={ThemePalette.DescribeBrush(host.InfoStrip.Background)}")
        Next
    End Sub

    ' The window's reads and the background work come back through the dispatcher.
    Private Function WaitFor(done As Func(Of Boolean), Optional seconds As Integer = 30) As Boolean
        Dim watch = Stopwatch.StartNew()
        Do Until done()
            If watch.Elapsed.TotalSeconds > seconds Then Return False
            Dispatcher.CurrentDispatcher.Invoke(Sub()
                                                End Sub, DispatcherPriority.Background)
            Thread.Sleep(20)
        Loop
        Return True
    End Function

    Private Function TempFolders(reveal As String) As Integer
        Return If(Directory.Exists(reveal), Directory.GetDirectories(reveal).Length, 0)
    End Function

    Private Sub CheckWithFileDo(folder As String, exe As String, reveal As String)
        Dim source = Path.Combine(folder, "tree")
        Directory.CreateDirectory(Path.Combine(source, "sub"))
        File.WriteAllText(Path.Combine(source, "one.txt"), "first")
        File.WriteAllText(Path.Combine(source, "three.txt"), "third")
        File.WriteAllText(Path.Combine(source, "sub", "two.txt"), "second")
        Dim out = Path.Combine(folder, "out")
        Directory.CreateDirectory(out)
        Dim box = Path.Combine(folder, "tree.fd-sec")
        Dim made = 0
        Environment.SetEnvironmentVariable(MakeVariable, Password)
        Try
            Places.RunFileDo(exe, {source, "secure", "to", box, "pe:" & MakeVariable, "--json"},
                             CancellationToken.None, TimeSpan.FromMinutes(2), made)
        Finally
            Environment.SetEnvironmentVariable(MakeVariable, Nothing)
        End Try
        If made <> 0 OrElse Not File.Exists(box) Then
            Check("sec:container-made", False, "filedo secure exit " & made.ToString())
            Return
        End If

        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Try
            w.JobSink = New RecordingSink() With {.Folder = folder}
            w.Runs = New RunStore(Path.Combine(folder, "store"))
            Dim asked = 0
            Dim answer = "not the password"
            w.SecretPassword = Function(container)
                                   asked += 1
                                   Return answer
                               End Function
            w.SecretInline = True
            Dim left = w.LeftHost
            left.NavigateTo(folder)
            w.RightHost.NavigateTo(out)
            WaitFor(Function() left.View.Folder = folder AndAlso w.RightHost.View.Folder = out)
            Dim item As New PanelItem("tree.fd-sec", New FileInfo(box).Length, DateTime.Now, False, FileAttributes.Normal)

            w.OpenArchive(left, item)
            Dim wrongNoticeOk = left.InfoStrip.Visibility = Visibility.Visible AndAlso
                                left.InfoText.Text = CommanderText.T("sec.wrong", w.LanguageCode) AndAlso
                                left.InfoTone = PanelInfoTone.[Error] AndAlso
                                ThemePalette.BrushMatchesRole(left.InfoStrip.Background, w.IsDark, "DangerTint") AndAlso
                                ThemePalette.BrushMatchesRole(left.InfoStrip.BorderBrush, w.IsDark, "Danger") AndAlso
                                Not ThemePalette.BrushMatchesRole(left.InfoStrip.Background, w.IsDark, "SurfaceSelected")
            Check("sec:wrong-password-leaves-nothing", asked = 1 AndAlso SecretPlace.Current.SessionOf(box) Is Nothing AndAlso
                  left.View.Folder = folder AndAlso TempFolders(reveal) = 0 AndAlso wrongNoticeOk,
                  $"tone={left.InfoTone} bg={ThemePalette.DescribeBrush(left.InfoStrip.Background)} text={left.InfoText.Text}")

            answer = Password
            w.OpenArchive(left, item)
            Dim listed = WaitFor(Function() left.View.Folder = box)
            Dim session = SecretPlace.Current.SessionOf(box)
            Check("sec:opens-as-folder", listed AndAlso session IsNot Nothing AndAlso asked = 2 AndAlso
                  SecretPlace.Current.Read(box).Items.Any(Function(i) i.Name = "sub" AndAlso i.IsFolder) AndAlso
                  SecretPlace.Current.Read(Path.Combine(box, "sub")).Items.Any(Function(i) i.Name = "two.txt"))
            If session Is Nothing Then Return

            w.UnpackContainer(session, "", New List(Of String) From {"one.txt", "sub"}, out)
            Check("sec:two-items-unpacked", File.Exists(Path.Combine(out, "one.txt")) AndAlso File.Exists(Path.Combine(out, "sub", "two.txt")) AndAlso
                  Not File.Exists(Path.Combine(out, "three.txt")) AndAlso TempFolders(reveal) = 0)

            Dim shown As String = Nothing
            w.SecretShow = Sub(p) shown = If(File.Exists(p), File.ReadAllText(p), Nothing)
            Dim third As New PanelItem("three.txt", 5, DateTime.Now, False, FileAttributes.Normal)
            Dim context = ActionContext.ForSelection(box, New List(Of PanelItem) From {third}, third)
            context.Host = left
            w.OpenInContainer(context, Nothing)
            Check("sec:view-is-a-temporary-copy", shown = "third" AndAlso TempFolders(reveal) = 1, shown)

            left.NavigateTo(folder)
            Dim emptied = WaitFor(Function() TempFolders(reveal) = 0)
            Check("sec:leaving-forgets-and-sweeps", emptied AndAlso SecretPlace.Current.SessionOf(box) Is Nothing AndAlso
                  session.Password Is Nothing AndAlso SecretPlace.Current.Read(box).ErrorCode = SecretPlace.Closed)

            WaitFor(Function() left.View.Folder = folder)
            w.OpenArchive(left, item)
            Check("sec:second-open-asks-again", asked = 3 AndAlso SecretPlace.Current.SessionOf(box) IsNot Nothing)

            WaitFor(Function() left.View.Folder = box)
            Dim inside = ActionContext.ForSelection(box, New List(Of PanelItem) From {third}, third)
            inside.Host = left
            inside.OtherHost = w.RightHost
            w.SetActive(False)
            Check("sec:sealed", w.RefusedInContainer(w.Actions.Find("files.delete"), inside) AndAlso
                  w.RefusedInContainer(w.Actions.Find("folder.new"), inside) AndAlso
                  Not w.RefusedInContainer(w.Actions.Find("files.copy"), inside) AndAlso
                  Not w.RefusedInContainer(w.Actions.Find("file.view"), inside))
            shown = Nothing
            w.RunAction(w.Actions.Find("file.view"), inside)
            Check("sec:f3-action", shown = "third", shown)
            w.RunAction(w.Actions.Find("files.copyBackground"), inside)
            Check("sec:f5-action", File.Exists(Path.Combine(out, "three.txt")))

            ' From a folder inside: a staging folder in the destination, then one FileDO job moves the items up.
            Dim out2 = Path.Combine(folder, "out2")
            Directory.CreateDirectory(out2)
            Dim sink = DirectCast(w.JobSink, RecordingSink)
            Dim before = sink.Requests.Count
            w.UnpackContainer(SecretPlace.Current.SessionOf(box), "sub", New List(Of String) From {"two.txt"}, out2)
            Dim moved = -1
            If sink.Requests.Count = before + 1 Then
                Places.RunFileDo(exe, sink.Requests(before).Handed.Concat({"--json"}), CancellationToken.None, TimeSpan.FromMinutes(1), moved)
            End If
            Check("sec:f5-from-inner-folder", moved = 0 AndAlso File.Exists(Path.Combine(out2, "two.txt")) AndAlso
                  Directory.GetDirectories(out2).Length = 0, "exit " & moved.ToString())

            ' A crash: the marker is let go, no stop file is written; the next start finds it.
            session = SecretPlace.Current.SessionOf(box)
            If session IsNot Nothing Then
                Dim problem As String = Nothing
                Dim holder = SecretPlace.Current.CopyOut(session, {"one.txt"}, problem)
                If holder IsNot Nothing Then
                    holder.Abandon()
                    SecretPlace.Current.SweepLeftovers()
                End If
                ' Only the abandoned run's folder goes: the F3 copy above is still held by the open container.
                Check("sec:next-start-sweeps", holder IsNot Nothing AndAlso
                      WaitFor(Function() Not Directory.Exists(holder.Directory), 10), problem)
            End If
        Finally
            w.CloseSecrets()
            w.Close()
            Check("sec:nothing-left-after-close", WaitFor(Function() TempFolders(reveal) = 0, 10), TempFolders(reveal).ToString())
        End Try
    End Sub
End Module
