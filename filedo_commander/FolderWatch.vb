Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading

' Refreshes a panel when its folder changes (FILEDO-0467, FILEDO-1614). One watcher per panel, on the
' folder shown only. It is made off the screen thread (a sleeping share may take long to answer), and a
' burst of changes becomes one refresh. Network folders also run a periodic fallback poll because SMB
' shares may refuse FileSystemWatcher or miss remote change notifications. A removable or CD drive is
' never watched: the watcher's open handle would block its safe removal.
Public NotInheritable Class FolderWatch
    Implements IDisposable

    Public Shared ReadOnly DefaultNetworkPollInterval As TimeSpan = TimeSpan.FromSeconds(4)

    Private ReadOnly _timer As DispatcherTimer
    Private ReadOnly _pollTimer As DispatcherTimer
    Private ReadOnly _gate As New Object()
    Private _watcher As FileSystemWatcher
    Private _folder As String

    ' FILEDO-1986: the first change shows almost at once; a folder that keeps changing is read again no sooner
    ' than the spacing after the last read.
    Friend Const FirstRefreshMs As Integer = 50
    Friend Const RefreshSpacingMs As Integer = 700
    Private _raisedAt As Long = -RefreshSpacingMs

    Friend Shared Function RefreshDelay(sinceLastMs As Long) As TimeSpan
        Return TimeSpan.FromMilliseconds(Math.Max(FirstRefreshMs, RefreshSpacingMs - sinceLastMs))
    End Function

    ' The self-test answers a drive's kind here; the default only asks Windows' drive table (no I/O).
    Friend DriveKindForTest As Func(Of String, DriveType) = Nothing

    Public Event Changed As EventHandler
    Public Event PollTick As EventHandler

    Public Sub New(dispatcher As Dispatcher)
        _timer = New DispatcherTimer(DispatcherPriority.Background, dispatcher) With {.Interval = TimeSpan.FromMilliseconds(FirstRefreshMs)}
        AddHandler _timer.Tick, Sub()
                                    _timer.Stop()
                                    _raisedAt = Environment.TickCount64
                                    If _pollTimer.IsEnabled Then
                                        _pollTimer.Stop()
                                        _pollTimer.Start()
                                    End If
                                    RaiseEvent Changed(Me, EventArgs.Empty)
                                End Sub
        _pollTimer = New DispatcherTimer(DispatcherPriority.Background, dispatcher) With {.Interval = DefaultNetworkPollInterval}
        AddHandler _pollTimer.Tick, Sub()
                                        If _folder IsNot Nothing AndAlso Not _timer.IsEnabled Then RaiseEvent PollTick(Me, EventArgs.Empty)
                                    End Sub
    End Sub

    ' The folder watched now, or Nothing.
    Public ReadOnly Property Folder As String
        Get
            Return _folder
        End Get
    End Property

    ' True while periodic fallback polling is active for the watched network folder.
    Public ReadOnly Property IsPolling As Boolean
        Get
            Return _pollTimer.IsEnabled
        End Get
    End Property

    Friend Property PollInterval As TimeSpan
        Get
            Return _pollTimer.Interval
        End Get
        Set(value As TimeSpan)
            _pollTimer.Interval = value
        End Set
    End Property

    ' Whether a folder lives on a network share (UNC path or mapped network drive).
    Public Shared Function IsNetworkFolder(folder As String,
                                           Optional kindOf As Func(Of String, DriveType) = Nothing) As Boolean
        If String.IsNullOrWhiteSpace(folder) Then Return False
        Dim root = DriveProbe.RootOf(folder)
        If root.Length = 0 Then Return False
        Dim kind = If(root.StartsWith("\\", StringComparison.Ordinal), DriveType.Network, If(kindOf, AddressOf KindOfDrive).Invoke(root))
        Return kind = DriveType.Network
    End Function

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
        If DevicePlace.IsDevicePath(folder) OrElse DevicePlace.IsListPath(folder) Then Return False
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
        _raisedAt = -RefreshSpacingMs
        _timer.Stop()
        _pollTimer.Stop()
        DropWatcher()
        If folder Is Nothing Then Return
        If IsNetworkFolder(folder, DriveKindForTest) Then _pollTimer.Start()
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
                                          If _folder Is Nothing OrElse _timer.IsEnabled Then Return
                                          _timer.Interval = RefreshDelay(Environment.TickCount64 - _raisedAt)
                                          _timer.Start()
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
        _pollTimer.Stop()
        DropWatcher()
    End Sub
End Class
