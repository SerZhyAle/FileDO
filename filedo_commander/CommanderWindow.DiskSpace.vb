Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The Disk space window as Commander opens it (FILEDO-1070): from the Tools menu for the active
' panel's folder, and from a drive button's right-click menu for the whole drive. The window is not
' modal, so "Open in active panel" and the jobs strip stay in view.
Partial Public NotInheritable Class CommanderWindow

    Private Sub OpenDiskSpace(folder As String, host As PanelHost)
        ' A folder on this PC or a share only: archives, secrets and devices have no folder to walk.
        If String.IsNullOrEmpty(folder) OrElse Places.IsInsideArchive(folder) OrElse SecretPlace.IsInside(folder) OrElse Not Directory.Exists(folder) Then
            ShowNote(host, DiskSpaceTexts.T("rootUnreadable", LanguageCode))
            Return
        End If
        Dim space As New DiskSpaceHost() With {
            .Role = AddressOf Role,
            .Language = LanguageCode,
            .Engine = AddressOf FileDoExe,
            .OpenPlace = Sub(place, name)
                             ActiveHost.NavigateTo(place, name)
                             Activate()
                         End Sub,
            .Offload = AddressOf OffloadFromDiskSpace}
        Dim window As New DiskSpaceWindow(folder, space) With {.Owner = Me}
        window.Show()
    End Sub

    ' The verified move of "files.offload", for an item that is not on a panel.
    Private Function OffloadFromDiskSpace(source As String) As Boolean
        Dim destination = If(OtherHost.View.Folder, "")
        Dim parent = If(Path.GetDirectoryName(source), "")
        If destination.Length = 0 OrElse SamePath(destination, parent) OrElse Places.IsInsideArchive(destination) OrElse
           SecretPlace.IsInside(destination) OrElse Not Directory.Exists(destination) Then Return False
        Dim command = ToolCommands.Offload(source, destination)
        Dim display = ToolCommands.Display(command)
        StartJob(Function() TypedPlan(display), New JobChoice() With {.Place = JobPlace.Background}, handed:=command, workingDir:=parent)
        Return True
    End Function

    Private Function DriveSpaceItem(host As PanelHost, entry As DriveEntry) As MenuItem
        If entry Is Nothing OrElse Not entry.Ready Then Return Nothing
        Dim item As New MenuItem() With {.Header = (Actions.Find("tool.spaceMap").Name(LanguageCode) & "  " & entry.Letter).Replace("_", "__")}
        AddHandler item.Click, Sub() OpenDiskSpace(entry.Root, host)
        Return item
    End Function
End Class
