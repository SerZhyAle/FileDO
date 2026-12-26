Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading

' Refreshes a panel when its folder changes (FILEDO-0467). One watcher per panel, on the folder shown
' only. It is made off the screen thread (a sleeping share may take long to answer), and a burst of
' changes becomes one refresh. A removable or CD drive is never watched: the watcher's open handle
' would block its safe removal.
Public NotInheritable Class FolderWatch
    Implements IDisposable

    Private ReadOnly _timer As DispatcherTimer
    Private ReadOnly _gate As New Object()
    Private _watcher As FileSystemWatcher
    Private _folder As String

    Public Event Changed As EventHandler

    Public Sub New(dispatcher As Dispatcher)
        _timer = New DispatcherTimer(DispatcherPriority.Background, dispatcher) With {.Interval = TimeSpan.FromMilliseconds(700)}
        AddHandler _timer.Tick, Sub()
                                    _timer.Stop()
                                    RaiseEvent Changed(Me, EventArgs.Empty)
                                End Sub
    End Sub

    ' The folder watched now, or Nothing.
    Public ReadOnly Property Folder As String
        Get
            Return _folder
        End Get
    End Property

    ' Whether a folder is watched: mode "local" (local disks), "all" (network too) or "never"; never
    ' is a list of folders or drives (";" or a new line between) that are left alone.
    Public Shared Function ShouldWatch(folder As String, mode As String, never As String,
                                       Optional kindOf As Func(Of String, DriveType) = Nothing) As Boolean
        If String.IsNullOrWhiteSpace(folder) OrElse mode = "never" Then Return False
        ' Inside an archive nothing is watched: a job that changes it rereads the panels (FILEDO-0444).
        If Places.IsInsideArchive(folder) OrElse SecretPlace.IsInside(folder) Then Return False
        If NetworkDevices.IsDevicesPath(folder) Then Return False
        If WorkingListStore.IsWorkingListPath(folder) Then Return False
        If AddonPlace.IsAddonPath(folder) Then Return False
        If DevicePlace.IsDevicePath(folder) Then Return False
        For Each part In If(never, "").Split({";"c, vbCr(0), vbLf(0)}, StringSplitOptions.RemoveEmptyEntries)
            Dim skip = part.Trim().TrimEnd("\"c)
            If skip.Length = 0 Then Continue For
            If folder.TrimEnd("\"c).Equals(skip, StringComparison.OrdinalIgnoreCase) OrElse
               folder.StartsWith(skip & "\", StringComparison.OrdinalIgnoreCase) Then Return False
        Next
        Dim root = DriveProbe.RootOf(folder)
        If root.Length = 0 Then Return False
        Dim kind = If(root.StartsWith("\\", StringComparison.Ordinal), DriveType.Network, If(kindOf, AddressOf KindOfDrive).Invoke(root))
        Select Case kind
            Case DriveType.Fixed, DriveType.Ram
                Return True
            Case DriveType.Network
                Return mode = "all"
        End Select
        Return False
    End Function

    Private Shared Function KindOfDrive(root As String) As DriveType
        Try
            Return New DriveInfo(root).DriveType
        Catch
            Return DriveType.Unknown
        End Try
    End Function

    Public Sub Watch(folder As String)
        If String.Equals(folder, _folder, StringComparison.OrdinalIgnoreCase) Then Return
        _folder = folder
        _timer.Stop()
        DropWatcher()
        If folder Is Nothing Then Return
        Task.Run(Sub() Start(folder))
    End Sub

    Private Sub Start(folder As String)
        Dim watcher As FileSystemWatcher = Nothing
        Try
            watcher = New FileSystemWatcher(folder) With {
                .NotifyFilter = NotifyFilters.FileName Or NotifyFilters.DirectoryName Or NotifyFilters.Size Or
                                NotifyFilters.LastWrite Or NotifyFilters.Attributes}
            AddHandler watcher.Changed, AddressOf OnChange
            AddHandler watcher.Created, AddressOf OnChange
            AddHandler watcher.Deleted, AddressOf OnChange
            AddHandler watcher.Renamed, Sub(s, e) Poke()
            AddHandler watcher.Error, Sub(s, e) Poke()
            watcher.EnableRaisingEvents = True
        Catch
            ' A folder that cannot be watched is only refreshed by Ctrl+R.
            watcher?.Dispose()
            Return
        End Try
        SyncLock _gate
            If String.Equals(folder, _folder, StringComparison.OrdinalIgnoreCase) AndAlso _watcher Is Nothing Then
                _watcher = watcher
                Return
            End If
        End SyncLock
        watcher.Dispose()
    End Sub

    Private Sub OnChange(sender As Object, e As FileSystemEventArgs)
        Poke()
    End Sub

    ' Not restarted while it runs: a folder that changes all the time still refreshes.
    Private Sub Poke()
        _timer.Dispatcher.BeginInvoke(Sub()
                                          If _folder IsNot Nothing AndAlso Not _timer.IsEnabled Then _timer.Start()
                                      End Sub)
    End Sub

    Private Sub DropWatcher()
        Dim old As FileSystemWatcher
        SyncLock _gate
            old = _watcher
            _watcher = Nothing
        End SyncLock
        old?.Dispose()
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        _folder = Nothing
        _timer.Stop()
        DropWatcher()
    End Sub
End Class
