Option Strict On
Option Explicit On
Option Infer On

Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Windows.Controls

' One virtual disk FileDO has registered, as "filedo vd status json" tells it.
Public NotInheritable Class VirtualDisk
    Public Property Name As String = ""
    Public Property Path As String = ""
    Public Property Locator As String = ""
    Public Property ContainerId As String = ""
    Public Property Protection As String = ""
    ' "X:" when mounted with a letter; "" otherwise.
    Public Property Letter As String = ""
    Public Property Mounted As Boolean

    ' What FileDO is asked to mount: the registry name, else the partition's locator, else the file.
    Public ReadOnly Property Target As String
        Get
            If Name.Length > 0 Then Return Name
            Return If(Locator.Length > 0, Locator, Path)
        End Get
    End Property

    Public ReadOnly Property Title As String
        Get
            Return If(Name.Length > 0, Name, If(Path.Length > 0, System.IO.Path.GetFileName(Path), Locator))
        End Get
    End Property
End Class

' One run of filedo: its exit code and both streams.
Public NotInheritable Class DiskRun
    Public Property ExitCode As Integer = -1
    Public Property Output As String = ""
    Public Property Errors As String = ""
End Class

' FileDO's virtual disks for the drive bar (FILEDO-0447). Commander only asks FileDO: it lists, mounts and
' unmounts; a password goes to FileDO in an environment variable, never on the command line.
Public Module VirtualDisks

    Public Const CredentialVariable As String = "FILEDO_SHELL_CRED"

    ' Test hooks: the program's answers and the Store build.
    Friend RunForTest As Func(Of IReadOnlyList(Of String), String, DiskRun) = Nothing
    Friend StoreForTest As Boolean? = Nothing

    Public Function Hidden() As Boolean
        If StoreForTest.HasValue Then Return StoreForTest.Value
        Return CommanderPlace.IsStoreBuild()
    End Function

    ' The registered disks in FileDO's order; Nothing when the answer is not a status document.
    Friend Function Parse(text As String) As List(Of VirtualDisk)
        Try
            Dim root = RunProcess.ParseAnswer(text)
            If root Is Nothing OrElse Word(root, "schema") <> "filedo.vd-status" Then Return Nothing
            Dim result As New List(Of VirtualDisk)()
            For Each row In root("disks").AsArray()
                If Word(row, "kind") <> "container" OrElse Word(row, "registered") <> "true" Then Continue For
                Dim disk As New VirtualDisk() With {
                    .Name = Word(row, "name"), .Path = Word(row, "path"), .Locator = Word(row, "locator"),
                    .ContainerId = Word(row, "container_id"), .Protection = Word(row, "protection")}
                Dim mount = TryCast(row("mount"), JsonObject)
                If mount IsNot Nothing Then
                    disk.Mounted = True
                    disk.Letter = Word(mount, "letter")
                End If
                result.Add(disk)
            Next
            Return result
        Catch
            Return Nothing
        End Try
    End Function

    Private Function Word(node As JsonNode, key As String) As String
        Return If(node?(key)?.ToString(), "")
    End Function

    Friend Function ListArguments() As String()
        Return {"vd", "status", "json"}
    End Function

    Friend Function MountArguments(disk As VirtualDisk, withCredential As Boolean) As String()
        Dim args As New List(Of String) From {"vd", "mount", disk.Target}
        If withCredential Then args.Add("pe:" & CredentialVariable)
        args.Add("--json")
        Return args.ToArray()
    End Function

    Friend Function UnmountArguments(disk As VirtualDisk) As String()
        Return {"vd", "unmount", If(disk.Letter.Length > 0, disk.Letter, disk.Target), "--json"}
    End Function

    ' FileDO's own plain reason for a run that did not end well.
    Friend Function ReasonOf(run As DiskRun) As String
        Dim text As String = Nothing
        Try
            text = RunProcess.ParseAnswer(run.Output)?("message")?.ToString()
        Catch
        End Try
        If String.IsNullOrWhiteSpace(text) Then
            text = run.Errors.Split({ControlChars.Lf}, StringSplitOptions.RemoveEmptyEntries).
                Select(Function(l) l.Trim()).LastOrDefault(Function(l) l.Length > 0)
        End If
        Return If(String.IsNullOrWhiteSpace(text), "exit " & run.ExitCode.ToString(Globalization.CultureInfo.InvariantCulture), text)
    End Function

    ' Blocks until FileDO ends: call it off the window's thread. limit = Nothing waits as long as it takes
    ' (a mount waits for the person at the Windows prompt and is never cut off half way).
    Friend Function Run(args As IReadOnlyList(Of String), password As String, Optional limit As TimeSpan? = Nothing) As DiskRun
        If RunForTest IsNot Nothing Then Return RunForTest(args, password)
        Dim result As New DiskRun()
        Try
            Dim cli = Places.FindCli()
            If cli Is Nothing Then
                result.Errors = CommanderText.T("vd.noList")
                Return result
            End If
            Dim info As New ProcessStartInfo(cli) With {.UseShellExecute = False, .CreateNoWindow = True,
                .RedirectStandardInput = True, .RedirectStandardOutput = True, .RedirectStandardError = True,
                .StandardOutputEncoding = New UTF8Encoding(False), .StandardErrorEncoding = New UTF8Encoding(False)}
            For Each a In args
                info.ArgumentList.Add(a)
            Next
            If password IsNot Nothing Then info.Environment(CredentialVariable) = password
            Places.MarkOwner(info)
            Using p = Process.Start(info)
                p.StandardInput.Close()
                Dim output = p.StandardOutput.ReadToEndAsync()
                Dim errors = p.StandardError.ReadToEndAsync()
                If Not p.WaitForExit(If(limit.HasValue, CInt(limit.Value.TotalMilliseconds), Timeout.Infinite)) Then
                    p.Kill(True)
                    Return result
                End If
                result.ExitCode = p.ExitCode
                ' A mount leaves FileDO's block server running; never wait on it for the end of a stream.
                If output.Wait(5000) Then result.Output = output.Result
                If errors.Wait(1000) Then result.Errors = errors.Result
            End Using
        Catch ex As Exception
            result.Errors = ex.Message
        End Try
        Return result
    End Function
End Module

' The disks in the drive menu. The list is asked for when the menu is built and each mount runs on its own
' task, so the window waits on neither.
Partial Public Class CommanderWindow

    Private ReadOnly _busyDisks As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

    ' Test hooks: run the tasks on this thread; answer the password question.
    Friend Property DisksInline As Boolean
    Friend Property DiskPasswordForTest As Func(Of String, String)

    ' "Virtual disks" with one item per registered disk; Nothing in the Store build. A mounted disk is unmounted by
    ' its item in the drive menu and opened by it where opens is True (the Devices menu, FILEDO-1149).
    Friend Function DiskMenuItem(host As PanelHost, Optional opens As Boolean = False) As MenuItem
        If VirtualDisks.Hidden() OrElse Not DriveBarShows(PanelOptions.DriveBarDisksSetting) Then Return Nothing
        Dim top As New MenuItem() With {.Header = TT("vd.menu"), .Tag = "place.disks"}
        SetMenuIcon(top, MenuGlyphs.ForRole("place.disks"))
        top.Items.Add(New MenuItem() With {.Header = TT("vd.reading"), .IsEnabled = False})
        DiskTask(Function() VirtualDisks.Run(VirtualDisks.ListArguments(), Nothing, TimeSpan.FromSeconds(30)),
                 Sub(run) FillDiskMenu(top, host, VirtualDisks.Parse(run.Output), opens))
        Return top
    End Function

    Private Sub FillDiskMenu(top As MenuItem, host As PanelHost, disks As List(Of VirtualDisk), opens As Boolean)
        top.Items.Clear()
        If disks Is Nothing OrElse disks.Count = 0 Then
            top.Items.Add(New MenuItem() With {.Header = TT(If(disks Is Nothing, "vd.noList", "vd.none")), .IsEnabled = False, .Tag = MenuGrouping.HeadingTag})
            Return
        End If
        Dim makeItem = Function(d As VirtualDisk) As MenuItem
                           Dim disk = d
                           Dim opensThis = opens AndAlso disk.Mounted AndAlso disk.Letter.Length > 0
                           Dim title = If(disk.Mounted, TF(If(opensThis, "vd.open", "vd.unmount"), disk.Letter, disk.Title), TF("vd.mount", disk.Title))
                           Dim item As New MenuItem() With {.Header = title.Replace("_", "__"), .Tag = disk, .IsChecked = disk.Mounted}
                           SetMenuIcon(item, MenuGlyphs.ForRole(If(opensThis, "vd.open", If(disk.Mounted, "vd.unmount", "vd.mount"))))
                           AddHandler item.Click, Sub()
                                                      If opensThis Then
                                                          OpenPlace(host, disk.Letter & "\")
                                                      ElseIf disk.Mounted Then
                                                          UnmountDisk(host, disk)
                                                      Else
                                                          MountDisk(host, disk)
                                                      End If
                                                  End Sub
                           Return item
                       End Function
        Dim budget = MenuItemBudget()
        If disks.Count <= budget Then
            For Each d In disks
                top.Items.Add(makeItem(d))
            Next
            Return
        End If
        Dim mountedItems = disks.Where(Function(d) d.Mounted).Select(makeItem).ToList()
        Dim unmountedItems = disks.Where(Function(d) Not d.Mounted).Select(makeItem).ToList()
        If mountedItems.Count > 0 AndAlso unmountedItems.Count > 0 Then
            Dim mountedTitle = CommanderText.T("menu.group.disksMounted", LanguageCode)
            Dim mountedIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.disksMounted"))
            top.Items.Add(MenuGrouping.MakeGroup(mountedTitle, MenuGrouping.PartitionItems(mountedItems, LanguageCode, mountedTitle, budget, mountedIcon).Cast(Of Control)(), iconFactory:=mountedIcon))
            Dim unmountedTitle = CommanderText.T("menu.group.disksUnmounted", LanguageCode)
            Dim unmountedIcon = MenuIconFactory(MenuGlyphs.ForGroup("menu.group.disksUnmounted"))
            top.Items.Add(MenuGrouping.MakeGroup(unmountedTitle, MenuGrouping.PartitionItems(unmountedItems, LanguageCode, unmountedTitle, budget, unmountedIcon).Cast(Of Control)(), iconFactory:=unmountedIcon))
        Else
            Dim all = mountedItems.Concat(unmountedItems).ToList()
            MenuGrouping.AddPartitioned(top.Items, all, LanguageCode, TT("vd.menu"), budget, MenuIconFactory(MenuGlyphs.ForRole("place.disks")))
        End If
    End Sub

    Private Sub DiskTask(work As Func(Of DiskRun), done As Action(Of DiskRun))
        If DisksInline Then
            done(work())
            Return
        End If
        Task.Run(work).ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() done(t.Result)))
    End Sub

    Friend Sub MountDisk(host As PanelHost, disk As VirtualDisk)
        If VirtualDisks.Hidden() OrElse _busyDisks.Contains(disk.Target) Then Return
        Dim password As String = Nothing
        If disk.Protection = "encrypted" Then
            password = If(DiskPasswordForTest IsNot Nothing, DiskPasswordForTest(disk.Title),
                          SecretPrompt.Ask(Me, disk.Title, LanguageCode, AddressOf Role))
            If String.IsNullOrEmpty(password) Then Return
        End If
        _busyDisks.Add(disk.Target)
        ShowNote(host, TF("vd.mounting", disk.Title))
        Dim letter = ""
        DiskTask(Function()
                     Dim run = VirtualDisks.Run(VirtualDisks.MountArguments(disk, password IsNot Nothing), password)
                     If run.ExitCode = 0 Then
                         Dim after = VirtualDisks.Parse(VirtualDisks.Run(VirtualDisks.ListArguments(), Nothing, TimeSpan.FromSeconds(30)).Output)
                         Dim mounted = after?.FirstOrDefault(Function(x) x.ContainerId = disk.ContainerId AndAlso x.Mounted)
                         If mounted IsNot Nothing Then letter = mounted.Letter
                     End If
                     Return run
                 End Function,
                 Sub(run)
                     _busyDisks.Remove(disk.Target)
                     If run.ExitCode <> 0 Then
                         ShowNote(host, disk.Title & ": " & VirtualDisks.ReasonOf(run))
                         Return
                     End If
                     If letter.Length > 0 Then
                         SetActive(host Is RightHost)
                         host.NavigateTo(letter & "\")
                     End If
                     RefreshDrives()
                 End Sub)
    End Sub

    Friend Sub UnmountDisk(host As PanelHost, disk As VirtualDisk)
        If VirtualDisks.Hidden() OrElse _busyDisks.Contains(disk.Target) Then Return
        _busyDisks.Add(disk.Target)
        ' A panel showing the drive leaves it first, so Commander's own watch does not hold the volume.
        If disk.Letter.Length > 0 Then
            For Each side In {LeftHost, RightHost}
                If If(side.View.Folder, "").StartsWith(disk.Letter, StringComparison.OrdinalIgnoreCase) Then
                    side.NavigateTo(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile))
                End If
            Next
        End If
        ShowNote(host, TF("vd.unmounting", disk.Title))
        DiskTask(Function() VirtualDisks.Run(VirtualDisks.UnmountArguments(disk), Nothing),
                 Sub(run)
                     _busyDisks.Remove(disk.Target)
                     If run.ExitCode <> 0 Then ShowNote(host, disk.Title & ": " & VirtualDisks.ReasonOf(run))
                     RefreshDrives()
                 End Sub)
    End Sub
End Class
