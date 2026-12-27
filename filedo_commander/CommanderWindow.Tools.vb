Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading

' FileDO's tools on the selection (FILEDO-0420): folder sizes, checksums, duplicates, the .fd-sec verbs,
' wipe, backup, verified move (offload) and, on a removable drive, the real-size test and clean. The long
' ones go to FileDO's job host in the background (FILEDO-0417's route) and settle on the jobs strip.
' Protect (FILEDO-1065) asks the new password twice and is a job of Commander's own on the strip; unsecure
' and reveal open FileDO in its own console, where the password is typed into FileDO's prompt. A password
' is never on a command line, so it never reaches history, the run store or a job log. FileDO runs out of
' process, so Commander keeps no handle on the selected items.
Partial Public NotInheritable Class CommanderWindow

    ' The tools of the file and folder right-click menu, in menu order.
    Friend Shared ReadOnly ToolMenuItems As String() = {
        "tool.hash", "tool.hashCreate", "tool.hashVerify", "tool.hashCompare", "tool.split", "tool.combine", "tool.duplicates", "tool.backup", "files.offload", "tool.secure", "tool.unsecure", "tool.reveal", "tool.wipe", "tool.holders", "tool.unblock"}

    ' The confirmation word wipe asks for (the same word as FileDO's own wipe page).
    Friend Const WipeWord As String = "WIPE"

    Private Sub AttachToolActions()
        AttachChecksumActions()
        AttachSplitActions()
        AttachHolderActions()
        AttachTempDirActions()
        AttachStatisticsActions()
        AttachPanel("tool.sizes", Sub(h) ShowFolderSizes(h))
        Attach("tool.hash", Sub(c) ToolJob(c, ToolCommands.Hash(c.Paths, ToolList(c.Paths))))
        Attach("tool.duplicates", Sub(c) OpenDuplicateReview(c))
        Attach("sync.folders", Sub(c) OpenFolderComparison())
        Attach("tool.backup", Sub(c) BackupFolder(c))
        Attach("files.offload", Sub(c) OffloadItem(c))
        Attach("tool.wipe", Sub(c) WipeItems(c))
        Attach("tool.secure", Sub(c) SecureItems(c))
        Attach("tool.unsecure", Sub(c) ToolConsole(c, ToolCommands.Unsecure(c.Paths(0))))
        Attach("tool.reveal", Sub(c) ToolConsole(c, ToolCommands.Reveal(c.Paths(0))))
        Attach("drive.test", Sub(c) DriveTool(RootOf(c.Folder), False))
        Attach("drive.clean", Sub(c) DriveTool(RootOf(c.Folder), True))
        For Each id In {"tool.unsecure", "tool.reveal"}
            Actions.Find(id).FileKinds = {"fd-sec"}
        Next
        AttachPanel("tool.spaceMap", Sub(h) OpenDiskSpace(h.View.Folder, h))
        LeftHost.DriveSpaceItem = Function(entry) DriveSpaceItem(LeftHost, entry)
        RightHost.DriveSpaceItem = Function(entry) DriveSpaceItem(RightHost, entry)
        LeftHost.WindowsMenu = Function(folder, own) ShowFolderMenu(LeftHost, folder, own)
        RightHost.WindowsMenu = Function(folder, own) ShowFolderMenu(RightHost, folder, own)
        LeftHost.DriveToolItems = AddressOf DriveToolItems
        RightHost.DriveToolItems = AddressOf DriveToolItems
    End Sub

    Private Shared Function RootOf(folder As String) As String
        If String.IsNullOrEmpty(folder) Then Return ""
        Try
            Return If(Path.GetPathRoot(folder), "")
        Catch
            Return ""
        End Try
    End Function

    ' Alt+Shift+Enter: the size of every folder in the panel, in the strip under the list (Space on one
    ' folder counts that folder the same way). Read-only, off the window's thread.
    Private Sub ShowFolderSizes(host As PanelHost)
        Dim names = host.View.List.Items.Where(Function(i) i.IsFolder AndAlso Not i.IsParent).Select(Function(i) i.Name).ToList()
        If names.Count = 0 Then
            host.ShowSelectionSize()
        Else
            host.ShowSizeOf(names)
        End If
    End Sub

    ' A list file for a selection of more than one item; Nothing for one item.
    Private Function ToolList(paths As List(Of String)) As String
        If paths Is Nothing OrElse paths.Count < 2 Then Return Nothing
        Dim listFile = _runStore.PathOf(_runStore.NewId(), ".tool.txt")
        JobPlanner.WriteList(listFile, paths)
        Return listFile
    End Function

    ' One tool command as a background job; it settles on the jobs strip with FileDO's verdict.
    Private Sub ToolJob(c As ActionContext, command As List(Of String))
        If command Is Nothing OrElse command.Count = 0 Then Return
        Dim folder = If(c.Folder, "")
        Dim display = ToolCommands.Display(command)
        StartJob(Function() TypedPlan(display), New JobChoice() With {.Place = JobPlace.Background}, handed:=command, workingDir:=folder)
    End Sub

    ' The same hand-over, synchronous (the self-test and anything already off the window's thread).
    Friend Function SubmitTool(command As List(Of String), folder As String, ByRef answer As JobAnswer) As RunRecord
        Return SubmitJob(TypedPlan(ToolCommands.Display(command)), New JobChoice() With {.Place = JobPlace.Background}, answer,
                         handed:=command, workingDir:=If(folder, ""))
    End Function

    ' Protect with a password (FILEDO-1065): the password twice, then one job on the strip. It reaches FileDO
    ' through the child's environment only; the job host and its queues never see it.
    Private Sub SecureItems(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim paths = c.Paths.ToList()
        If paths.Count = 0 Then Return
        Dim name = If(paths.Count = 1, Path.GetFileName(paths(0)), ItemsText(paths))
        Dim password = AskNewPassword(paths(0), name, "sec.dlg.newPassword")
        If String.IsNullOrEmpty(password) Then Return
        Dim again = AskNewPassword(paths(0), name, "sec.dlg.again")
        If String.IsNullOrEmpty(again) Then Return
        If Not String.Equals(password, again, StringComparison.Ordinal) Then
            ShowNote(host, TT("sec.mismatch"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim listFile = ToolList(paths)
        Dim command = ToolCommands.Secure(paths, listFile)
        Dim work = Function(token As CancellationToken) As SevenZipOutcome
                       Dim outcome As New SevenZipOutcome()
                       Dim problem = SecretPlace.Current.Secure(command, password, token)
                       outcome.Stopped = token.IsCancellationRequested
                       If problem IsNot Nothing AndAlso Not outcome.Stopped Then outcome.Problem = TF("sec.secureFailed", problem)
                       If listFile IsNot Nothing Then SecretPlace.TryDelete(listFile)
                       Return outcome
                   End Function
        ' Not ended with the window: a protect that has started is left to finish its container.
        Dim inline = SevenZipInline
        If SecretInline Then SevenZipInline = True
        Try
            StartSevenZipJob(TF("sec.run.secure", ItemsText(paths)), paths(0), False, work, "fdsec")
        Finally
            SevenZipInline = inline
        End Try
    End Sub

    Private Function AskNewPassword(path As String, name As String, labelKey As String) As String
        If SecretPassword IsNot Nothing Then Return SecretPassword.Invoke(path)
        Return SecretPrompt.Ask(Me, name, LanguageCode, AddressOf Role, Actions.Find("tool.secure").Name(LanguageCode),
                                labelKey, "sec.dlg.protect")
    End Function

    ' The .fd-sec verbs that read a container: FileDO in a console that stays open, so its password prompt is FileDO's own.
    Private Sub ToolConsole(c As ActionContext, command As List(Of String))
        If command Is Nothing OrElse command.Count = 0 Then Return
        Dim arguments = String.Join(" ", command.Select(Function(a) ArgQuoting.EscapeArg(a)))
        Try
            CommandLineRun.Start(New LinePlan() With {.Kind = LineKind.FileDo, .Arguments = "--origin owner " & arguments}, "filedo " & arguments, If(c.Folder, ""), True)?.Dispose()
        Catch
            ShowNote(If(c.Host, ActiveHost), String.Format(CommanderText.T("cmdline.failed", LanguageCode), "filedo"))
        End Try
    End Sub

    ' Back up a folder: a verified zip in the other panel's folder (or beside the folder when that is the same place).
    Private Sub BackupFolder(c As ActionContext)
        Dim target = If(OtherHost.View.Folder, "")
        If target.Length = 0 OrElse Places.IsInsideArchive(target) OrElse SecretPlace.IsInside(target) Then target = c.Folder
        If c.Paths.Count = 1 Then
            ToolJob(c, ToolCommands.Backup(c.Paths(0), target))
            Return
        End If
        If c.Paths.Count > 1 Then
            Dim chainFile = _runStore.PathOf(_runStore.NewId(), ".chain.json")
            Dim cmds = c.Paths.Select(Function(source) ToolCommands.Backup(source, target)).ToList()
            File.WriteAllText(chainFile, System.Text.Json.JsonSerializer.Serialize(cmds))
            Dim folder = If(c.Folder, "")
            Dim sources = c.Paths.ToList()
            StartJob(Function()
                         Dim plan As New RunPlan() With {.Kind = RunKind.Command, .SavedChain = chainFile}
                         plan.Sources.AddRange(sources)
                         Return plan
                     End Function,
                     New JobChoice() With {.Place = JobPlace.Background}, workingDir:=folder)
        End If
    End Sub

    ' Verified move (Alt+Shift+F6): copy into the other panel's folder, check by SHA-256 read-back, then the
    ' original to the Recycle Bin - one offload job per item, or one chained job for multiple items.
    Private Sub OffloadItem(c As ActionContext)
        Dim destination = If(OtherHost.View.Folder, "")
        If destination.Length = 0 OrElse SamePath(destination, c.Folder) OrElse Places.IsInsideArchive(destination) OrElse SecretPlace.IsInside(destination) Then
            ShowNote(If(c.Host, ActiveHost), TT("run.sameFolder"))
            Return
        End If
        If c.Paths.Count = 1 Then
            ToolJob(c, ToolCommands.Offload(c.Paths(0), destination))
            Return
        End If
        If c.Paths.Count > 1 Then
            Dim chainFile = _runStore.PathOf(_runStore.NewId(), ".chain.json")
            Dim cmds = c.Paths.Select(Function(source) ToolCommands.Offload(source, destination)).ToList()
            File.WriteAllText(chainFile, System.Text.Json.JsonSerializer.Serialize(cmds))
            Dim folder = If(c.Folder, "")
            Dim sources = c.Paths.ToList()
            StartJob(Function()
                         Dim plan As New RunPlan() With {.Kind = RunKind.Command, .SavedChain = chainFile}
                         plan.Sources.AddRange(sources)
                         Return plan
                     End Function,
                     New JobChoice() With {.Place = JobPlace.Background}, workingDir:=folder)
        End If
    End Sub

    ' Wipe: refused on the system drive and Windows' own folders; else only after the typed word.
    Private Sub WipeItems(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim paths = c.Paths
        If paths.Count = 0 Then Return
        If paths.Any(Function(p) ToolCommands.IsSystemPlace(p)) Then
            ShowNote(host, TT("tool.systemRefused"))
            Return
        End If
        Dim typed = TextPrompt.Ask(Me, Actions.Find("tool.wipe").Name(LanguageCode), TF("tool.wipeAsk", ItemsText(paths), WipeWord), "",
                                   Actions.Find("tool.wipe").Name(LanguageCode), LanguageCode, AddressOf Role,
                                   helpSurface:=CommanderHelpContent.Tools)
        If typed Is Nothing OrElse Not String.Equals(typed.Trim(), WipeWord, StringComparison.OrdinalIgnoreCase) Then
            If typed IsNot Nothing Then ShowNote(host, TF("tool.wipeWord", WipeWord))
            Return
        End If
        Dim command = ToolCommands.Wipe(paths, typed, ToolList(paths))
        If command Is Nothing Then Return
        ToolJob(c, command)
    End Sub

    ' The real-size test and clean of a drive: removable drives only, never the system drive.
    Friend Sub DriveTool(root As String, clean As Boolean)
        Dim why = ToolCommands.DriveRefusal(root, DriveKindOf(root))
        If why IsNot Nothing Then
            ShowNote(ActiveHost, TT(why))
            Return
        End If
        ' FILEDO-0561: clean runs with --yes, so the question is asked here; Cancel is the default answer.
        If clean AndAlso Not ConfirmPrompt.Ask(Me, Actions.Find("drive.clean").Name(LanguageCode), TF("tool.cleanAsk", root),
                                               Actions.Find("drive.clean").Name(LanguageCode), LanguageCode, AddressOf Role,
                                               helpSurface:=CommanderHelpContent.Tools) Then Return
        Dim c As New ActionContext() With {.Folder = root, .Host = ActiveHost}
        ToolJob(c, If(clean, ToolCommands.DriveClean(root), ToolCommands.DriveTest(root)))
    End Sub

    Private Shared Function DriveKindOf(root As String) As DriveType
        Try
            Return New DriveInfo(root).DriveType
        Catch
            Return DriveType.Unknown
        End Try
    End Function

    ' The tools of the right-click menu that fit the selection, as (actionId, name, run) triples.
    Friend Function ToolMenuActionExtras(c As ActionContext) As List(Of Tuple(Of String, String, Action))
        Dim list As New List(Of Tuple(Of String, String, Action))()
        If c Is Nothing OrElse Places.IsInsideArchive(c.Folder) OrElse SecretPlace.IsInside(c.Folder) Then Return list
        For Each id In ToolMenuItems
            Dim a = Actions.Find(id)
            If a Is Nothing OrElse Not a.CanRun OrElse Not c.Fits(a) OrElse (a.IsEnabled IsNot Nothing AndAlso Not a.IsEnabled.Invoke()) Then Continue For
            Dim action = a
            list.Add(Tuple.Create(a.Id, a.Name(LanguageCode), New Action(Sub() RunAction(action, c))))
        Next
        Return list
    End Function

    ' The tools of the right-click menu that fit the selection, as (name, run) pairs.
    Friend Function ToolMenuExtras(c As ActionContext) As List(Of Tuple(Of String, Action))
        Return ToolMenuActionExtras(c).Select(Function(t) Tuple.Create(t.Item2, t.Item3)).ToList()
    End Function

    ' The drive tools of one drive's right-click menu: test and clean of a removable drive, then safe removal.
    Friend Function DriveToolItems(entry As DriveEntry) As List(Of MenuItem)
        Dim items As New List(Of MenuItem)()
        If entry Is Nothing Then Return items
        If ToolCommands.DriveRefusal(entry.Root, entry.Kind) IsNot Nothing Then
            AddEjectItem(items, entry)
            Return items
        End If
        For Each pair In {Tuple.Create("drive.test", False), Tuple.Create("drive.clean", True)}
            Dim clean = pair.Item2
            Dim mi As New MenuItem() With {.Header = (Actions.Find(pair.Item1).Name(LanguageCode) & "  " & entry.Letter).Replace("_", "__")}
            SetMenuIcon(mi, MenuGlyphs.ForAction(pair.Item1))
            AddHandler mi.Click, Sub() DriveTool(entry.Root, clean)
            ' FILEDO-0425: F1 on the highlighted tool is the page of the tools.
            AddHandler mi.PreviewKeyDown,
                Sub(s, e)
                    If e.Key <> Key.F1 OrElse Keyboard.Modifiers <> ModifierKeys.None Then Return
                    e.Handled = True
                    If Not e.IsRepeat Then CommanderHelp.OpenPage(Me, CommanderHelpContent.Tools, LanguageCode)
                End Sub
            items.Add(mi)
        Next
        AddEjectItem(items, entry)
        Return items
    End Function
End Class

' The FileDO commands of the tools (FILEDO-0420), without "filedo": pure, so the self-test proves them.
Public Module ToolCommands

    Public Function Display(command As List(Of String)) As String
        Return String.Join(" ", command.Select(Function(a) ArgQuoting.EscapeArg(a)))
    End Function

    ' One item by name, more through the list file.
    Public Function Hash(paths As List(Of String), listFile As String) As List(Of String)
        If paths Is Nothing OrElse paths.Count = 0 Then Return Nothing
        If paths.Count = 1 Then Return New List(Of String) From {"hash", paths(0)}
        Return New List(Of String) From {"hash", "--items-from", listFile}
    End Function

    Public Function Duplicates(folder As String) As List(Of String)
        If String.IsNullOrEmpty(folder) Then Return Nothing
        Return New List(Of String) From {folder, "cd"}
    End Function

    Public Function Secure(paths As List(Of String), listFile As String) As List(Of String)
        If paths Is Nothing OrElse paths.Count = 0 Then Return Nothing
        If paths.Count = 1 Then Return New List(Of String) From {paths(0), "secure"}
        Return New List(Of String) From {"secure", "--items-from", listFile}
    End Function

    Public Function Unsecure(container As String) As List(Of String)
        If String.IsNullOrEmpty(container) Then Return Nothing
        Return New List(Of String) From {container, "unsecure", "here"}
    End Function

    Public Function Reveal(container As String) As List(Of String)
        If String.IsNullOrEmpty(container) Then Return Nothing
        Return New List(Of String) From {container, "reveal"}
    End Function

    Public Function Backup(folder As String, target As String) As List(Of String)
        If String.IsNullOrEmpty(folder) OrElse String.IsNullOrEmpty(target) Then Return Nothing
        Return New List(Of String) From {"backup", folder, "to", target, "y", "--verified"}
    End Function

    Public Function Offload(source As String, destination As String) As List(Of String)
        If String.IsNullOrEmpty(source) OrElse String.IsNullOrEmpty(destination) Then Return Nothing
        Return New List(Of String) From {"offload", source, "to", destination, "--yes"}
    End Function

    ' Nothing unless the typed word is the wipe word and no path is a system place.
    Public Function Wipe(paths As List(Of String), typed As String, listFile As String) As List(Of String)
        If paths Is Nothing OrElse paths.Count = 0 Then Return Nothing
        If Not String.Equals(If(typed, "").Trim(), CommanderWindow.WipeWord, StringComparison.Ordinal) Then Return Nothing
        If paths.Any(Function(p) IsSystemPlace(p)) Then Return Nothing
        If paths.Count = 1 Then Return New List(Of String) From {paths(0), "wipe", "--yes"}
        Return New List(Of String) From {"wipe", "--items-from", listFile, "--yes"}
    End Function

    Public Function DriveTest(root As String) As List(Of String)
        Return New List(Of String) From {root, "test"}
    End Function

    Public Function DriveClean(root As String) As List(Of String)
        Return New List(Of String) From {root, "clean", "--yes"}
    End Function

    ' The system drive's root and Windows' own folder.
    Public Function IsSystemPlace(p As String) As Boolean
        If String.IsNullOrEmpty(p) Then Return True
        Dim full As String
        Try
            full = Path.GetFullPath(p).TrimEnd("\"c)
        Catch
            Return True
        End Try
        Dim sysRoot = SystemRoot().TrimEnd("\"c)
        If String.Equals(full, sysRoot, StringComparison.OrdinalIgnoreCase) Then Return True
        Dim windows = Environment.GetFolderPath(Environment.SpecialFolder.Windows).TrimEnd("\"c)
        If windows.Length > 0 AndAlso (String.Equals(full, windows, StringComparison.OrdinalIgnoreCase) OrElse
                                       full.StartsWith(windows & "\", StringComparison.OrdinalIgnoreCase)) Then Return True
        Return False
    End Function

    Public Function SystemRoot() As String
        Dim d = Environment.GetEnvironmentVariable("SystemDrive")
        If String.IsNullOrEmpty(d) Then d = "C:"
        Return d.TrimEnd("\"c) & "\"
    End Function

    ' Why a drive tool is refused (a text key), or Nothing when it may run.
    Public Function DriveRefusal(root As String, kind As DriveType) As String
        If String.IsNullOrEmpty(root) Then Return "tool.notRemovable"
        If String.Equals(root.TrimEnd("\"c), SystemRoot().TrimEnd("\"c), StringComparison.OrdinalIgnoreCase) Then Return "tool.systemRefused"
        If kind <> DriveType.Removable Then Return "tool.notRemovable"
        Return Nothing
    End Function
End Module
