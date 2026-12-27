Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading.Tasks

' "Safely remove" and "Unmount cleanly" in the menu of one drive (FILEDO-1067). Every tab of both panels
' leaves the drive before FileDO asks Windows, so Commander never holds it itself.
Partial Public NotInheritable Class CommanderWindow

    Private Sub AddEjectItem(items As List(Of MenuItem), entry As DriveEntry)
        Dim root = entry.Root
        ' A FileDO virtual disk is an iSCSI disk to Windows; it is unmounted, not removed.
        If SafeRemove.BusOf(root) = SafeRemove.BusIscsi Then
            If VirtualDisks.Hidden() Then Return
            Dim unmount As New MenuItem() With {.Header = (SafeRemove.T(LanguageCode, "unmount") & "  " & entry.Letter).Replace("_", "__")}
            SetMenuIcon(unmount, MenuGlyphs.ForRole("vd.unmount"))
            AddHandler unmount.Click, Sub() UnmountDisk(ActiveHost, New VirtualDisk() With {.Name = entry.Letter, .Letter = entry.Letter, .Mounted = True})
            items.Add(unmount)
            Return
        End If
        ' A removable drive of the list needs no question to the disk.
        If entry.Kind <> DriveType.Removable AndAlso Not SafeRemove.CanEject(root) Then Return
        If ToolCommands.DriveRefusal(root, DriveType.Removable) IsNot Nothing Then Return
        Dim item As New MenuItem() With {.Header = (SafeRemove.T(LanguageCode, "button") & "  " & entry.Letter).Replace("_", "__")}
        SetMenuIcon(item, MenuGlyphs.ForRole("drive.eject"))
        AddHandler item.Click, Sub() EjectDrive(ActiveHost, entry.Letter)
        items.Add(item)
    End Sub

    ' letter: "E:".
    Friend Sub EjectDrive(host As PanelHost, letter As String)
        Dim onDrive = Function(p As String) p IsNot Nothing AndAlso p.StartsWith(letter, StringComparison.OrdinalIgnoreCase)
        Dim job = ActiveJobs.FirstOrDefault(Function(j) onDrive(j.FirstItem) OrElse onDrive(j.Destination))
        If job IsNot Nothing Then
            ShowNote(host, SafeRemove.T(LanguageCode, "job", letter, job.Kind.ToString() & " " & job.FirstItem), tone:=PanelInfoTone.[Error])
            Return
        End If
        For Each side In {LeftHost, RightHost}
            LeaveDrive(side, onDrive)
        Next
        If onDrive(Environment.CurrentDirectory) Then Environment.CurrentDirectory = Environment.SystemDirectory
        Dim lang = LanguageCode
        Dim cli = If(String.IsNullOrEmpty(FileDoCli), Places.FindCli(), FileDoCli)
        ShowNote(host, SafeRemove.T(lang, "removing", letter))
        Task.Run(Function() SafeRemove.Run(cli, letter, lang)).ContinueWith(
            Sub(t)
                Dispatcher.BeginInvoke(
                    Sub()
                        Dim result = t.Result
                        RefreshDrives()
                        If result.Removed Then
                            ShowNote(host, result.Text)
                        Else
                            ShowNote(host, result.Text, SafeRemove.T(lang, "retry"), Sub() EjectDrive(host, letter), PanelInfoTone.[Error])
                        End If
                    End Sub)
            End Sub)
    End Sub

    ' A tab on the drive goes to the last folder its panel showed elsewhere, else to the user's folder.
    Private Sub LeaveDrive(side As PanelHost, onDrive As Func(Of String, Boolean))
        Dim away = side.BackFolders.LastOrDefault(Function(f) Not onDrive(f) AndAlso Directory.Exists(f))
        If away Is Nothing Then away = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile)
        If onDrive(away) Then away = ToolCommands.SystemRoot()
        Dim shownThere = onDrive(side.View.Folder)
        Dim moved = shownThere
        For Each openTab In side.State.Tabs
            If Not onDrive(openTab.Folder) Then Continue For
            openTab.Folder = away
            moved = True
        Next
        If Not moved Then Return
        If shownThere Then
            If side.State.Current IsNot Nothing Then side.State.Current.Folder = away
            If side.View.IsBranchView Then side.View.ExitBranchView(False)
            side.ShowCurrentTab()
        End If
        side.RefreshTabs()
    End Sub
End Class
