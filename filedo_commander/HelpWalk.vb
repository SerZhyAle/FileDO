Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows.Interop
Imports System.Windows.Threading

' The F1 walk of the jobs surfaces (FILEDO-0564), a test switch for the stage machine:
'
'   filedo_commander.exe --help-walk <log file>
'
' It shows the real windows over the demo folder of HelpCaptureScene, posts a real F1 key message to the
' window that has the Win32 focus and records the address Help would have opened (Help.OpenerForTest, so
' no browser starts). It needs an interactive desktop. Exit 0 every surface opened its own page, 1 not.
Partial Friend NotInheritable Class HelpCaptureScene

    Friend Const WalkSwitch As String = "--help-walk"

    Private Const WmKeyDown As Integer = &H100
    Private Const WmKeyUp As Integer = &H101
    Private Const VkF1 As Integer = &H70

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function PostMessage(hWnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr) As Boolean
    End Function

    <DllImport("user32.dll")>
    Private Shared Function GetFocus() As IntPtr
    End Function

    Private ReadOnly _opened As New List(Of String)()
    Private ReadOnly _walkLog As New StringBuilder()
    Private _walkFailed As Integer
    Private _walkPassed As Integer

    Friend Shared Function RunWalk(args As String()) As Integer
        If args.Length <> 2 Then Return 2
        Return New HelpCaptureScene(Nothing, Path.GetFullPath(args(1)), "en", "dark").Walk()
    End Function

    Private Function Walk() As Integer
        Using watchdog As New Timer(Sub(state)
                                        File.WriteAllText(_out, _walkLog.ToString() & "FAIL  the walk did not end" & Environment.NewLine)
                                        Environment.Exit(1)
                                    End Sub, Nothing, TimeSpan.FromSeconds(WatchdogSeconds), Timeout.InfiniteTimeSpan)
            Try
                _demo = CreateDemo()
                SharedPrefs.ValuesForTest = New Dictionary(Of String, Object) From {
                    {SharedPrefs.LanguageValueName, _lang}, {SharedPrefs.ThemeValueName, _theme}}
                SharedPrefs.LanguageOverride = _lang
                CommanderPlace.PointerFileOverride = Path.Combine(_demo, "settings-folder.txt")
                Environment.SetEnvironmentVariable("FILEDO_STATE_DIR", Path.Combine(_demo, "state"))
                Help.OpenerForTest = Sub(a) _opened.Add(a)

                Dim app As New Application() With {.ShutdownMode = ShutdownMode.OnExplicitShutdown}
                AddHandler app.DispatcherUnhandledException,
                    Sub(s, e)
                        WalkResult("walk:no-exception", False, e.Exception.GetType().Name & ": " & e.Exception.Message)
                        e.Handled = True
                        app.Shutdown()
                    End Sub
                app.Dispatcher.BeginInvoke(New Action(Async Sub()
                                                          Try
                                                              Await WalkSurfaces(app)
                                                          Catch ex As Exception
                                                              WalkResult("walk:no-exception", False, ex.GetType().Name & ": " & ex.Message)
                                                          Finally
                                                              app.Shutdown()
                                                          End Try
                                                      End Sub))
                app.Run()
            Catch ex As Exception
                WalkResult("walk:no-exception", False, ex.GetType().Name & ": " & ex.Message)
            Finally
                Help.OpenerForTest = Nothing
                RemoveDemo(_demo)
            End Try
        End Using
        _walkLog.AppendLine("help-walk: " & _walkPassed.ToString() & " passed, " & _walkFailed.ToString() & " failed")
        File.WriteAllText(_out, _walkLog.ToString())
        Return If(_walkFailed = 0 AndAlso _walkPassed > 0, 0, 1)
    End Function

    Private Sub WalkResult(name As String, ok As Boolean, detail As String)
        If ok Then _walkPassed += 1 Else _walkFailed += 1
        _walkLog.AppendLine(If(ok, "PASS  ", "FAIL  ") & name & " - " & detail)
    End Sub

    ' One F1 press on what has the focus in `target`; exactly one page must be asked for. An anchor of
    ' "*" is not checked (a Settings page adds the focused row).
    Private Async Function PressF1(name As String, target As Visual, page As String, Optional anchor As String = "") As Task
        Await Task.Delay(500)
        _opened.Clear()
        Dim handle = GetFocus()
        If handle = IntPtr.Zero Then handle = DirectCast(PresentationSource.FromVisual(target), HwndSource).Handle
        Dim focused = If(Keyboard.FocusedElement Is Nothing, "none", Keyboard.FocusedElement.GetType().Name)
        PostMessage(handle, WmKeyDown, New IntPtr(VkF1), New IntPtr(&H3B0001))
        PostMessage(handle, WmKeyUp, New IntPtr(VkF1), New IntPtr(&HC03B0001))
        Await Task.Delay(500)
        Dim address = If(_opened.Count = 1, _opened(0), "")
        Dim parts = address.Split("#"c)
        Dim ok = parts(0).Split("?"c)(0).EndsWith("/" & page & ".html", StringComparison.Ordinal) AndAlso
                 (anchor = "*" OrElse If(parts.Length > 1, parts(1), "") = anchor)
        Dim shown = If(address = "", _opened.Count.ToString() & " pages asked", address.Substring(address.LastIndexOf("/"c) + 1))
        WalkResult(name, ok, "expected " & page & If(anchor = "" OrElse anchor = "*", "", "#" & anchor) & " | actual " & shown & " (focus " & focused & ")")
    End Function

    ' F1 in the modal window `open` shows, from inside its message loop; then the window is closed.
    Private Async Function WalkModal(app As Application, window As CommanderWindow, name As String, open As Action,
                                     page As String, Optional anchor As String = "") As Task
        Dim finished As New TaskCompletionSource(Of Boolean)()
        Dim unused = window.Dispatcher.BeginInvoke(DispatcherPriority.ApplicationIdle, New Action(
            Async Sub()
                Dim dialog = app.Windows.OfType(Of Window)().LastOrDefault(Function(w) w IsNot window AndAlso w.IsVisible)
                Try
                    If dialog Is Nothing Then
                        WalkResult(name, False, "no window opened")
                    Else
                        dialog.Activate()
                        Await PressF1(name, dialog, page, anchor)
                    End If
                Finally
                    dialog?.Close()
                    finished.TrySetResult(True)
                End Try
            End Sub))
        open()
        Await finished.Task
    End Function

    Private Shared Sub ShowOnScreen(shown As Window)
        shown.Left = 0
        shown.Activate()
    End Sub

    Private Async Function WalkSurfaces(app As Application) As Task
        Dim store As New SettingsStore(Path.Combine(_demo, "settings"), "DEMO")
        store.PcPart.SetString(SettingsPageAdvanced.PointedTcSetting, Path.Combine(_demo, "totalcmd"))
        store.PcPart.Save()
        Dim window As New CommanderWindow(store, _theme) With {.StartFolder = Nothing}
        window.WindowStartupLocation = WindowStartupLocation.Manual
        window.WindowState = WindowState.Normal
        window.Left = 0
        window.Top = 0
        window.Width = WindowWidth
        window.Height = WindowHeight
        window.Feed = New JobFeed(Path.Combine(_demo, "run-cards"))
        window.JobSink = New RecordingSink() With {.Folder = _demo}
        window.StripActionsInline = True
        app.MainWindow = window
        window.Show()
        Try
            window.Activate()
            Await ShowFolder(window.LeftHost, Path.Combine(_demo, "Documents"))
            Await ShowFolder(window.RightHost, Path.Combine(_demo, "Pictures"))
            SeedJobs()
            window.RefreshStrip()
            Await Idle(window.Dispatcher)

            window.RouteKey(Key.J, ModifierKeys.Control, False)
            Await PressF1("jobs-strip", window, CommanderHelpContent.JobsStrip)
            window.RouteKey(Key.Escape, ModifierKeys.None, False)

            Await WalkModal(app, window, "job-details", Sub() window.ShowJobDetails(RunningJob), CommanderHelpContent.JobDetails)
            Await WalkModal(app, window, "queue-window", Sub() window.ShowQueues(), CommanderHelpContent.Queues)
            Await WalkModal(app, window, "queue-choice",
                            Sub() QueuePrompt.Ask(window, New List(Of String) From {"USB"}, _lang, AddressOf window.Role),
                            CommanderHelpContent.Queues, HelpContent.AnchorOf("queue-pick"))
            Dim clashing = New List(Of String) From {Path.Combine(_demo, "Documents", "budget.xlsx")}
            Await WalkModal(app, window, "clash-list",
                            Sub() ClashListWindow.Ask(window, clashing, _lang, AddressOf window.Role), CommanderHelpContent.Clashes)
            Await WalkModal(app, window, "undo-list", Sub() UndoListWindow.Show(window),
                            CommanderHelpContent.JobsStrip, HelpContent.AnchorOf("undo-run"))
            Await WalkModal(app, window, "close-question",
                            Sub() ClosePrompt.Ask(window, window.Title, "3", _lang, AddressOf window.Role),
                            CommanderHelpContent.SettingsId("when-closes"), HelpContent.AnchorOf("on-close"))

            Dim list = window.LeftView.List
            window.SetActive(False)
            For i = 0 To list.Items.Count - 1
                If String.Equals(list.Items(i).Name, "budget.xlsx", StringComparison.OrdinalIgnoreCase) Then list.MoveCursor(i)
            Next
            Await WalkModal(app, window, "wipe-confirmation", Sub() window.RunForCapture("tool.wipe"), CommanderHelpContent.Tools)

            ' A removable drive that is not there: the menu item is real, its command is never run.
            Dim item = window.DriveToolItems(New DriveEntry("Z:\", DriveType.Removable)).FirstOrDefault()
            If item Is Nothing Then
                WalkResult("drive-tool-item", False, "no menu item")
            Else
                Dim menu As New ContextMenu() With {.PlacementTarget = window}
                menu.Items.Add(item)
                menu.IsOpen = True
                Await Idle(window.Dispatcher)
                item.Focus()
                Await PressF1("drive-tool-item", item, CommanderHelpContent.Tools)
                menu.IsOpen = False
            End If

            ' FILEDO-0726: the three windows of M6 Part 2.
            Dim renamed = MultiRename.ReadItems(DemoRenameFiles())
            Await WalkModal(app, window, "multi-rename",
                            Sub() window.AskMultiRename(renamed, Path.Combine(_demo, "Documents")), CommanderHelpContent.RenameMany)
            Await WalkModal(app, window, "compare-folders", Sub() ShowOnScreen(MakeDemoComparison(window)), CommanderHelpContent.CompareFolders)
            Await WalkModal(app, window, "duplicates", Sub() ShowOnScreen(MakeDemoDuplicates(window)), CommanderHelpContent.Duplicates)
            Await WalkModal(app, window, "statistics", Sub() window.ShowStatistics(), CommanderHelpContent.Statistics)

            For Each pageId In {"jobs-queues", "history-undo", "when-closes", "bars", "user-commands", "helper-programs",
                                "rename-presets", "compare-sync", "columns", "add-ons"}
                Dim settings = CommanderSettings.Open(window, pageId)
                settings.Activate()
                Await Idle(window.Dispatcher)
                Await PressF1("settings-" & pageId, settings, CommanderHelpContent.SettingsId(pageId), "*")
            Next
            CommanderSettings.Current?.Close()

            Dim demoButton = BarItem.Button(ButtonKind.Action, "tool.backup", caption:="Back up folder")
            Await WalkModal(app, window, "button-editor",
                            Sub()
                                Dim ed As New ButtonEditor(demoButton, True, New String() {"USB"}, _lang, AddressOf window.Role) With {
                                    .Owner = window, .FontFamily = window.FontFamily}
                                ed.ShowDialog()
                            End Sub, CommanderHelpContent.ButtonEditor)
            Await WalkModal(app, window, "chain-editor",
                            Sub()
                                Dim ed = window.MakeChainEditor(ChainFiles.Sample(), True)
                                ed.Owner = window
                                ed.ShowDialog()
                            End Sub, CommanderHelpContent.ChainEditor)
            Await WalkModal(app, window, "command-preview",
                            Sub() TextPrompt.Ask(window, "Preview", "Command line", Path.Combine(_demo, "Documents", "notes.txt"),
                                                 "Run", _lang, AddressOf window.Role, 0,
                                                 helpSurface:=CommanderHelpContent.CommandPreview),
                            CommanderHelpContent.SettingsId("user-commands"), HelpContent.AnchorOf("command-preview"))
        Finally
            window.Close()
        End Try
    End Function
End Class
