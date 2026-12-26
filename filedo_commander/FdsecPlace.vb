Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Threading

' FileDO's secret containers as folders (FILEDO-0446). A path that runs through a ".fd-sec" file is a folder
' inside that container while its session is open. The session is the only place the password lives: it goes
' to FileDO through the child's environment ("pe:"), never on a command line, in a file or in history.
' Temporary copies are FileDO's own ("fdsec extract --temp"): the run holds its folder until Commander writes
' its stop file. Beside each stop file lies a marker Commander holds open, so the next start sees which runs
' were left by a crash and tells them to remove their copies.
Public NotInheritable Class SecretPlace

    Public Shared ReadOnly Property Current As New SecretPlace()

    Public Const Extension As String = ".fd-sec"
    ' The read error code of a path whose container has no open session (TimedRead.ErrorText).
    Public Const Closed As Integer = -44403
    ' FileDO's exit classes: wrong password or no container at all (one outcome), and a damaged one.
    Public Const WrongOrNot As Integer = 20
    Public Const Damaged As Integer = 21
    Private Const PasswordVariable As String = "FILEDO_CMDR_SECRET"
    Private Const ReadyMark As String = "Temporary folder ready: "
    Private Const PathNotFound As Integer = 3

    Public Property FileDoCli As String
    Public Property ListLimit As TimeSpan = TimeSpan.FromSeconds(60)
    ' Where stop files, their markers and entry lists go.
    Public Property Folder As String

    Private ReadOnly _sessions As New List(Of SecretSession)()

    Private ReadOnly Property RunFolder As String
        Get
            Return If(Folder, Path.Combine(CommanderTemp.PrivateRoot, "secret"))
        End Get
    End Property

    Private Function Cli() As String
        If Not String.IsNullOrEmpty(FileDoCli) AndAlso File.Exists(FileDoCli) Then Return FileDoCli
        Return Places.FindCli()
    End Function

    ' ---- the path form --------------------------------------------------------------------------------

    Public Shared Function IsContainerName(name As String) As Boolean
        Return name IsNot Nothing AndAlso name.EndsWith(Extension, StringComparison.OrdinalIgnoreCase)
    End Function

    ' The container a path runs through (the container itself or a folder inside it); Nothing otherwise.
    Public Shared Function ContainerOf(folder As String) As String
        If String.IsNullOrEmpty(folder) OrElse folder.IndexOf(Extension, StringComparison.OrdinalIgnoreCase) < 0 Then Return Nothing
        Dim full As String
        Try
            full = Path.GetFullPath(folder).TrimEnd("\"c)
        Catch
            Return Nothing
        End Try
        Dim at = 0
        Do
            Dim slash = full.IndexOf("\"c, at)
            Dim part = If(slash < 0, full, full.Substring(0, slash))
            If IsContainerName(part) AndAlso File.Exists(part) Then Return part
            If slash < 0 Then Return Nothing
            at = slash + 1
        Loop
    End Function

    Public Shared Function IsInside(folder As String) As Boolean
        Return ContainerOf(folder) IsNot Nothing
    End Function

    ' What may be written into the settings for a folder: a path into a container (its inner names are sealed)
    ' is cut back to the folder the container lies in, whether or not the container is still there.
    Public Shared Function Persisted(folder As String) As String
        If String.IsNullOrEmpty(folder) OrElse folder.IndexOf(Extension, StringComparison.OrdinalIgnoreCase) < 0 Then Return folder
        Dim at = 0
        Do
            Dim slash = folder.IndexOf("\"c, at)
            Dim part = If(slash < 0, folder, folder.Substring(0, slash))
            If IsContainerName(part) AndAlso Not Directory.Exists(part) Then Return If(Path.GetDirectoryName(part), folder)
            If slash < 0 Then Return folder
            at = slash + 1
        Loop
    End Function

    ' ---- sessions -------------------------------------------------------------------------------------

    ' The open session of a container; owner Nothing = any window's.
    Public Function SessionOf(container As String, Optional owner As Object = Nothing) As SecretSession
        SyncLock _sessions
            Return _sessions.FirstOrDefault(Function(s) String.Equals(s.Container, container, StringComparison.OrdinalIgnoreCase) AndAlso
                                                        (owner Is Nothing OrElse s.Owner Is owner))
        End SyncLock
    End Function

    Public Function SessionsOf(owner As Object) As List(Of SecretSession)
        SyncLock _sessions
            Return _sessions.Where(Function(s) s.Owner Is owner).ToList()
        End SyncLock
    End Function

    Public Sub Register(session As SecretSession, owner As Object)
        session.Owner = owner
        SyncLock _sessions
            _sessions.Add(session)
        End SyncLock
    End Sub

    ' Forgets the password and tells every run that holds a copy to remove it.
    Public Sub Close(session As SecretSession)
        SyncLock _sessions
            _sessions.Remove(session)
        End SyncLock
        session.Close()
    End Sub

    ' ---- reading --------------------------------------------------------------------------------------

    ' Lists a container with the password; Nothing with exitCode and problem set when it does not open.
    Public Function Open(container As String, password As String, token As CancellationToken,
                         ByRef exitCode As Integer, ByRef problem As String) As SecretSession
        problem = Nothing
        Dim answer = Run(password, {"fdsec", "list", container, "pe:" & PasswordVariable, "--json", "nohist"}, Nothing, token, ListLimit, exitCode)
        Dim rows = TryCast(answer?("data")?("entries"), JsonArray)
        If exitCode <> 0 OrElse rows Is Nothing Then
            problem = If(Cli() Is Nothing, CommanderText.T("arc.noFileDo"), Places.ProblemOf(answer, exitCode))
            Return Nothing
        End If
        Return New SecretSession(container, password, Parse(rows))
    End Function

    Friend Shared Function Parse(rows As JsonArray) As List(Of ArchiveEntry)
        Dim list As New List(Of ArchiveEntry)(rows.Count)
        For Each row In rows
            Dim name = row?("path")?.ToString()
            If String.IsNullOrEmpty(name) Then Continue For
            Dim entry As New ArchiveEntry() With {.Path = name.Trim("/"c)}
            Try
                entry.IsFolder = row("dir").GetValue(Of Boolean)()
                entry.Size = CLng(row("size").GetValue(Of Double)())
            Catch
            End Try
            Dim stamp = row?("modified")?.ToString()
            Dim utc As DateTime
            If Not String.IsNullOrEmpty(stamp) AndAlso
               DateTime.TryParse(stamp, CultureInfo.InvariantCulture, DateTimeStyles.AdjustToUniversal Or DateTimeStyles.AssumeUniversal, utc) Then
                entry.Modified = utc.ToLocalTime()
            End If
            list.Add(entry)
        Next
        Return list
    End Function

    ' The panel's read of a folder inside a container (FolderReader.Read hands it here): from the session's
    ' listing, so nothing is asked again.
    Public Function Read(folder As String) As FolderReader.Result
        Dim watch = Stopwatch.StartNew()
        Dim full = Path.GetFullPath(folder).TrimEnd("\"c)
        Dim container = ContainerOf(full)
        Dim items As New List(Of PanelItem) From {PanelItem.Parent()}
        If container Is Nothing Then Return New FolderReader.Result(full, items, PathNotFound, watch.Elapsed)
        Dim session = SessionOf(container)
        If session Is Nothing OrElse Not session.Unchanged() Then Return New FolderReader.Result(full, items, Closed, watch.Elapsed)
        Dim found As Boolean
        items.AddRange(ArchivePlace.Children(session.Entries, Places.InnerOf(full, container), found))
        Return New FolderReader.Result(full, items, If(found, 0, PathNotFound), watch.Elapsed)
    End Function

    ' ---- copies ---------------------------------------------------------------------------------------

    ' Unpacks entries into a temporary folder that FileDO holds until the holder is stopped; answers the
    ' holder (Directory set), or Nothing with problem set.
    Public Function CopyOut(session As SecretSession, entries As IEnumerable(Of String), ByRef problem As String,
                            Optional token As CancellationToken = Nothing) As SecretHolder
        problem = Nothing
        Dim exe = Cli()
        Dim password = session.Password
        If exe Is Nothing OrElse password Is Nothing Then
            problem = If(exe Is Nothing, CommanderText.T("arc.noFileDo"), CommanderText.T("sec.closed"))
            Return Nothing
        End If
        Dim holder As SecretHolder = Nothing
        Try
            token.ThrowIfCancellationRequested()
            Directory.CreateDirectory(RunFolder)
            holder = New SecretHolder(Path.Combine(RunFolder, Guid.NewGuid().ToString("N").Substring(0, 12)))
            JobPlanner.WriteList(holder.ListFile, entries)
            Dim info = StartInfo(exe, password, {"fdsec", "extract", session.Container, "--temp", "--entries-from", holder.ListFile,
                                                 "--stop-file", holder.StopFile, "pe:" & PasswordVariable, "nohist"})
            Dim p = Process.Start(info)
            p.StandardInput.Close()
            holder.Attach(p)
            ' From here a closing container stops this run too.
            If Not session.Hold(holder) Then holder.Signal()
            Using cancel = token.Register(Sub() holder.Signal())
                Dim errors = p.StandardError.ReadToEndAsync()
                Dim last = ""
                Dim line = p.StandardOutput.ReadLine()
                Do While line IsNot Nothing
                    Dim at = line.IndexOf(ReadyMark, StringComparison.Ordinal)
                    If at >= 0 Then
                        holder.Directory = line.Substring(at + ReadyMark.Length).Trim()
                        Exit Do
                    End If
                    If line.Trim().Length > 0 Then last = line.Trim()
                    line = p.StandardOutput.ReadLine()
                Loop
                holder.DropList()
                If holder.Directory IsNot Nothing Then
                    Dim rest = p.StandardOutput.ReadToEndAsync()
                    If Not token.IsCancellationRequested Then Return holder
                End If
                p.WaitForExit()
                Dim said = errors.Result.Split({vbLf}, StringSplitOptions.RemoveEmptyEntries).Select(Function(t) t.Trim()).LastOrDefault(Function(t) t.Length > 0)
                problem = If(said, If(last.Length > 0, last, "exit " & p.ExitCode.ToString(CultureInfo.InvariantCulture)))
            End Using
        Catch ex As Exception
            problem = ex.Message
        End Try
        holder?.Signal()
        holder?.DropList()
        Return Nothing
    End Function

    ' Unpacks entries into a folder that stays (F5); the token stops FileDO through a stop file. Answers the
    ' problem, or Nothing when everything was written or the run was stopped.
    Public Function Extract(session As SecretSession, entries As IEnumerable(Of String), destination As String,
                            token As CancellationToken) As String
        Dim password = session.Password
        If password Is Nothing Then Return CommanderText.T("sec.closed")
        If Cli() Is Nothing Then Return CommanderText.T("arc.noFileDo")
        Directory.CreateDirectory(RunFolder)
        Dim base = Path.Combine(RunFolder, Guid.NewGuid().ToString("N").Substring(0, 12))
        Dim list = base & ".txt"
        Dim stopFile = base & ".stop"
        Dim markerPath = base & ".owner"
        Dim marker As FileStream = Nothing
        Try
            ' Held while the list of names exists: after a crash the next start removes the list.
            marker = New FileStream(markerPath, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None)
            JobPlanner.WriteList(list, entries)
            Dim code = 0
            Dim answer = Run(password, {"fdsec", "extract", session.Container, "to", destination, "--entries-from", list,
                                        "--on-conflict", "keep", "--stop-file", stopFile, "pe:" & PasswordVariable, "--json", "nohist"},
                             stopFile, token, TimeSpan.FromHours(12), code)
            If token.IsCancellationRequested OrElse code = 0 Then Return Nothing
            Return Places.ProblemOf(answer, code)
        Finally
            TryDelete(list)
            TryDelete(stopFile)
            marker?.Dispose()
            TryDelete(markerPath)
        End Try
    End Function

    ' Protects what the command names (FILEDO-1065); the originals stay. Answers the problem, or Nothing when
    ' everything was written; the token stops FileDO through a stop file.
    Public Function Secure(command As IEnumerable(Of String), password As String, token As CancellationToken) As String
        If Cli() Is Nothing Then Return CommanderText.T("arc.noFileDo")
        Directory.CreateDirectory(RunFolder)
        Dim stopFile = Path.Combine(RunFolder, Guid.NewGuid().ToString("N").Substring(0, 12) & ".stop")
        Dim args As New List(Of String) From {"--stop-file", stopFile}
        args.AddRange(command)
        args.AddRange({"pe:" & PasswordVariable, "--json"})
        Try
            Dim code = 0
            Dim answer = Run(password, args, stopFile, token, TimeSpan.FromHours(12), code)
            Return If(code = 0, Nothing, Places.ProblemOf(answer, code))
        Finally
            TryDelete(stopFile)
        End Try
    End Function

    ' ---- what a crash left ------------------------------------------------------------------------------

    ' Runs of a Commander that is gone are told to remove their copies; a copy whose run is gone too (a
    ' restart, a killed process) is removed by FileDO's own sweep, which every FileDO start performs.
    Public Sub SweepLeftovers()
        Try
            If Directory.Exists(RunFolder) Then
                For Each marker In Directory.GetFiles(RunFolder, "*.owner")
                    Dim base = marker.Substring(0, marker.Length - ".owner".Length)
                    Try
                        Using New FileStream(marker, FileMode.Open, FileAccess.ReadWrite, FileShare.None)
                        End Using
                    Catch
                        Continue For ' a running Commander holds it
                    End Try
                    TryDelete(base & ".txt")
                    Dim stopFile = base & ".stop"
                    If Not File.Exists(stopFile) Then
                        File.WriteAllText(stopFile, "")
                    ElseIf File.GetLastWriteTimeUtc(stopFile) < DateTime.UtcNow.AddMinutes(-10) Then
                        TryDelete(stopFile)
                        TryDelete(marker)
                    End If
                Next
            End If
            Dim root = RevealRoot()
            Dim exe = Cli()
            If exe Is Nothing OrElse Not Directory.Exists(root) OrElse Not Directory.EnumerateDirectories(root, "ex-*").Any() Then Return
            ' Any ordinary FileDO start sweeps; this one has nothing else to do and writes no history.
            Dim code = 0
            Places.RunFileDo(exe, {"fdsec", "list", Path.Combine(RunFolder, "none" & Extension), "--json", "nohist"},
                             CancellationToken.None, ListLimit, code)
        Catch
        End Try
    End Sub

    Friend Shared Function RevealRoot() As String
        Dim chosen = Environment.GetEnvironmentVariable("FILEDO_FDSEC_REVEAL_ROOT")
        If Not String.IsNullOrEmpty(chosen) Then Return chosen
        Return CommanderAppData.DefaultRevealRoot()
    End Function

    Friend Shared Sub TryDelete(file As String)
        Try
            IO.File.Delete(file)
        Catch
        End Try
    End Sub

    Friend Shared Function StartInfo(exe As String, password As String, args As IEnumerable(Of String)) As ProcessStartInfo
        Dim info As New ProcessStartInfo(exe) With {.UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardInput = True,
                                                    .RedirectStandardOutput = True, .RedirectStandardError = True,
                                                    .StandardOutputEncoding = New UTF8Encoding(False), .StandardErrorEncoding = New UTF8Encoding(False)}
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        info.Environment(PasswordVariable) = password
        Places.MarkOwner(info)
        Return info
    End Function

    ' One FileDO run with the password; a cancelled or overdue run is asked to stop, then ended.
    Private Function Run(password As String, args As IEnumerable(Of String), stopFile As String, token As CancellationToken,
                         limit As TimeSpan, ByRef exitCode As Integer) As JsonNode
        exitCode = -1
        Dim exe = Cli()
        If exe Is Nothing Then Return Nothing
        Try
            Using p = Process.Start(StartInfo(exe, password, args))
                p.StandardInput.Close()
                Dim output = p.StandardOutput.ReadToEndAsync()
                Dim errors = p.StandardError.ReadToEndAsync()
                Dim watch = Stopwatch.StartNew()
                Dim asked As Stopwatch = Nothing
                Do Until p.WaitForExit(50)
                    If asked Is Nothing AndAlso (token.IsCancellationRequested OrElse watch.Elapsed > limit) Then
                        asked = Stopwatch.StartNew()
                        If stopFile IsNot Nothing Then File.WriteAllText(stopFile, "")
                    End If
                    If asked IsNot Nothing AndAlso (stopFile Is Nothing OrElse asked.Elapsed > TimeSpan.FromSeconds(10)) Then
                        p.Kill(True)
                        Return Nothing
                    End If
                Loop
                p.WaitForExit()
                exitCode = p.ExitCode
                Return RunProcess.ParseAnswer(output.Result)
            End Using
        Catch
            Return Nothing
        End Try
    End Function
End Class

' One open container: its listing, the password while it is open, and the runs that hold temporary copies.
Public NotInheritable Class SecretSession
    Public ReadOnly Property Container As String
    Public ReadOnly Property Entries As List(Of ArchiveEntry)
    Friend Property Password As String
    Friend Property Owner As Object
    Private ReadOnly _length As Long
    Private ReadOnly _written As DateTime
    Private ReadOnly _holders As New List(Of SecretHolder)()
    Private _closed As Boolean

    Friend Sub New(container As String, password As String, entries As List(Of ArchiveEntry))
        Me.Container = container
        Me.Password = password
        Me.Entries = entries
        Try
            Dim info As New FileInfo(container)
            _length = info.Length
            _written = info.LastWriteTimeUtc
        Catch
        End Try
    End Sub

    Public Function Unchanged() As Boolean
        Try
            Dim info As New FileInfo(Container)
            Return info.Exists AndAlso info.Length = _length AndAlso info.LastWriteTimeUtc = _written
        Catch
            Return False
        End Try
    End Function

    Public ReadOnly Property Holders As List(Of SecretHolder)
        Get
            SyncLock _holders
                Return _holders.ToList()
            End SyncLock
        End Get
    End Property

    ' False when the container was closed meanwhile.
    Friend Function Hold(holder As SecretHolder) As Boolean
        SyncLock _holders
            _holders.Add(holder)
            Return Not _closed
        End SyncLock
    End Function

    Friend Sub Close()
        SyncLock _holders
            _closed = True
            Password = Nothing
            For Each h In _holders
                h.Signal()
            Next
        End SyncLock
    End Sub
End Class

' A FileDO run that keeps one temporary folder until its stop file appears.
Public NotInheritable Class SecretHolder
    Public Property Directory As String
    Public ReadOnly Property StopFile As String
    Friend ReadOnly Property ListFile As String
    Private ReadOnly _markerPath As String
    Private _marker As FileStream
    Private _process As Process

    Friend Sub New(base As String)
        StopFile = base & ".stop"
        ListFile = base & ".txt"
        _markerPath = base & ".owner"
        _marker = New FileStream(_markerPath, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None)
    End Sub

    Friend Sub Attach(p As Process)
        _process = p
        p.EnableRaisingEvents = True
        AddHandler p.Exited, Sub() Ended()
        If p.HasExited Then Ended()
    End Sub

    ' Tells the run to remove its folder; it waits out a program that still holds a file.
    Public Sub Signal()
        SyncLock Me
            If _marker Is Nothing Then Return
            Try
                File.WriteAllText(StopFile, "")
            Catch
            End Try
        End SyncLock
        If _process Is Nothing Then Ended()
    End Sub

    Public Function Wait(milliseconds As Integer) As Boolean
        Try
            Return _process Is Nothing OrElse _process.WaitForExit(Math.Max(0, milliseconds))
        Catch
            Return True
        End Try
    End Function

    Friend Sub DropList()
        SecretPlace.TryDelete(ListFile)
    End Sub

    ' What a crash leaves: the marker is let go and no stop file is written (the self-test).
    Friend Sub Abandon()
        SyncLock Me
            _marker?.Dispose()
            _marker = Nothing
        End SyncLock
    End Sub

    Private Sub Ended()
        SyncLock Me
            If _marker Is Nothing Then Return
            _marker.Dispose()
            _marker = Nothing
            SecretPlace.TryDelete(StopFile)
            SecretPlace.TryDelete(ListFile)
            SecretPlace.TryDelete(_markerPath)
        End SyncLock
    End Sub
End Class
