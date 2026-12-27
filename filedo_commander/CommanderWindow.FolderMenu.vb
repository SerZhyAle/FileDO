Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The right-click on a drive button, a tab, a pinned folder and a folder of the path line (FILEDO-1084): Windows' own
' menu of that drive or folder, with Commander's entries of the button after it.
Partial Public Class CommanderWindow

    ' The self-test's seam: takes the menu instead of showing it.
    Friend Property OnFolderMenuForTest As Action(Of String, List(Of ShellMenuExtra))

    Friend Function ShowFolderMenu(host As PanelHost, folder As String, own As ContextMenu) As Boolean
        If Not HasWindowsMenu(folder) Then Return False
        SetActive(host Is RightHost)
        ' Some entries word themselves as their menu opens.
        own?.RaiseEvent(New RoutedEventArgs(ContextMenu.OpenedEvent, own))
        Dim extras = If(own Is Nothing, New List(Of ShellMenuExtra)(), ExtrasOf(own.Items))
        Dim folderCtx As New ActionContext() With {.Folder = folder, .Host = host, .OtherHost = If(host Is LeftHost, RightHost, LeftHost)}
        Dim addonExtras = AddonMenuItems(folderCtx)
        If addonExtras.Count > 0 Then
            extras.Add(New ShellMenuExtra With {
                .Text = AddonTexts.T("addon.menu", LanguageCode),
                .SubItems = addonExtras,
                .SeparatorBefore = extras.Count > 0
            })
        End If
        If OnFolderMenuForTest IsNot Nothing Then
            OnFolderMenuForTest.Invoke(folder, extras)
            Return True
        End If
        Dim shown = False
        Try
            shown = ShellMenu.ShowWithItems(Me, folder, Nothing, PointToScreen(Mouse.GetPosition(Me)), extras)
        Finally
            SyncFKeyBar()
        End Try
        If shown Then
            RefreshDrives()
            host.RereadKeepingMarks()
        End If
        Return shown
    End Function

    ' A folder Windows can reach now. A share that does not answer at once keeps the button's own menu: the shell would
    ' hold the window for it.
    Friend Shared Function HasWindowsMenu(folder As String) As Boolean
        If String.IsNullOrEmpty(folder) OrElse Not Path.IsPathFullyQualified(folder) OrElse QuickViewContent.IsVirtualPath(folder) OrElse
           WorkingListStore.IsWorkingListPath(folder) OrElse NetworkDevices.IsDevicesPath(folder) OrElse DevicePlace.IsListPath(folder) OrElse
           SecretPlace.IsInside(folder) OrElse Places.IsInsideArchive(folder) Then Return False
        Try
            ' A drive without a disk in it still has its menu (Eject, Format).
            If folder.Length = 3 Then
                Dim kind = New DriveInfo(folder).DriveType
                If kind = DriveType.Removable OrElse kind = DriveType.CDRom Then Return True
            End If
            Dim found = Task.Run(Function() Directory.Exists(folder))
            Return found.Wait(500) AndAlso found.Result
        Catch
            Return False
        End Try
    End Function

    Private Shared Function ExtrasOf(items As ItemCollection) As List(Of ShellMenuExtra)
        Dim list As New List(Of ShellMenuExtra)()
        Dim separate = False
        For Each entry In items
            If TypeOf entry Is Separator Then separate = True
            Dim item = TryCast(entry, MenuItem)
            If item Is Nothing OrElse Not item.IsEnabled Then Continue For
            Dim extra As New ShellMenuExtra With {.Text = If(TryCast(item.Header, String), "").Replace("__", "_"), .SeparatorBefore = separate}
            If item.HasItems Then
                extra.SubItems = ExtrasOf(item.Items)
            Else
                extra.Run = Sub() item.RaiseEvent(New RoutedEventArgs(MenuItem.ClickEvent, item))
            End If
            separate = False
            If extra.Text.Length > 0 Then list.Add(extra)
        Next
        Return list
    End Function
End Class
