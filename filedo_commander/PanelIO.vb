Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks

' The parts of FILEDO-0401 that wait on disks: the drive list of the drive bar and a folder read
' with a time-out. A NAS that sleeps or a second PC that is off can keep a call waiting for a long
' time; neither ever runs on the screen thread, and the panel gives up waiting after a while while
' the late call finishes (or not) on its own.

' One drive of the drive bar: letter, kind, label, free and total space.
Public NotInheritable Class DriveEntry
    Public ReadOnly Property Root As String
    Public ReadOnly Property Kind As DriveType
    Public Property Label As String = ""
    Public Property FreeBytes As Long = -1
    Public Property TotalBytes As Long = -1
    ' False when the drive did not answer in time or has no media.
    Public Property Ready As Boolean
    ' A place without a letter (a phone, FILEDO-0450): the button's words and the kind's text key.
    Public Property Caption As String
    Public Property KindText As String

    Public Sub New(root As String, kind As DriveType)
        Me.Root = root
        Me.Kind = kind
    End Sub

    ' "C:" for "C:\".
    Public ReadOnly Property Letter As String
        Get
            Return Root.TrimEnd("\"c)
        End Get
    End Property

    Public Shared Function KindKey(kind As DriveType) As String
        Select Case kind
            Case DriveType.Fixed : Return "drive.fixed"
            Case DriveType.Network : Return "drive.network"
            Case DriveType.Removable : Return "drive.removable"
            Case DriveType.CDRom : Return "drive.cdrom"
            Case DriveType.Ram : Return "drive.ram"
            Case Else : Return "drive.other"
        End Select
    End Function

    ' "C:  local disk  [System]  120 G free of 476 G", or "Z:  network drive - not answering".
    Public Function Describe(lang As String, culture As Globalization.CultureInfo) As String
        Dim kindText = CommanderText.T(If(Me.KindText, KindKey(Kind)), lang)
        If Caption IsNot Nothing Then Return Caption & "  " & kindText
        Dim head = Letter & "  " & kindText & If(String.IsNullOrEmpty(Label), "", "  [" & Label & "]")
        If Not Ready Then Return head & " - " & CommanderText.T("drive.notready", lang)
        Return head & "  " & String.Format(culture, CommanderText.T("drive.space", lang),
                                           PanelCounts.SizeText(FreeBytes, culture), PanelCounts.SizeText(TotalBytes, culture))
    End Function
End Class

Public Module DriveProbe

    ' How long one drive may take to tell its label and space.
    Public Property DriveWait As TimeSpan = TimeSpan.FromMilliseconds(1500)

    ' Test hook: replaces the per-drive query (the self-test simulates a drive that does not answer).
    Friend QueryForTest As Func(Of DriveEntry, Boolean) = Nothing

    ' The drives in letter order, each asked in parallel and given DriveWait to answer. Removable
    ' drives without media are left out when hideEmptyRemovable is set.
    Public Function List(Optional hideEmptyRemovable As Boolean = True) As List(Of DriveEntry)
        Dim entries As New List(Of DriveEntry)()
        For Each d In DriveInfo.GetDrives()
            entries.Add(New DriveEntry(d.Name, d.DriveType))
        Next
        Dim tasks = entries.Select(Function(e) Task.Run(Function() Query(e))).ToArray()
        Try
            Task.WaitAll(tasks, DriveWait)
        Catch
        End Try
        For i = 0 To entries.Count - 1
            entries(i).Ready = tasks(i).Status = TaskStatus.RanToCompletion AndAlso tasks(i).Result
        Next
        Return entries.Where(Function(e) e.Ready OrElse Not (hideEmptyRemovable AndAlso (e.Kind = DriveType.Removable OrElse e.Kind = DriveType.CDRom))).
                       OrderBy(Function(e) e.Root, StringComparer.OrdinalIgnoreCase).ToList()
    End Function

    ' Asks one drive; the answer goes into a copy that is only published when it came in time.
    Public Function Query(entry As DriveEntry) As Boolean
        Dim hook = QueryForTest
        If hook IsNot Nothing Then Return hook(entry)
        Try
            Dim d As New DriveInfo(entry.Root)
            If Not d.IsReady Then Return False
            Dim label = d.VolumeLabel
            Dim free = d.AvailableFreeSpace
            Dim total = d.TotalSize
            SyncLock entry
                entry.Label = label
                entry.FreeBytes = free
                entry.TotalBytes = total
            End SyncLock
            Return True
        Catch
            Return False
        End Try
    End Function

    ' The drive of a folder ("C:\" or "\\server\share\"), or "" when it has none.
    Public Function RootOf(folder As String) As String
        Try
            Dim root = Path.GetPathRoot(folder)
            If String.IsNullOrEmpty(root) Then Return ""
            Return If(root.EndsWith("\", StringComparison.Ordinal), root, root & "\")
        Catch
            Return ""
        End Try
    End Function
End Module

' Checks syntactic validity of a typed or navigated path before Path.GetFullPath can silently treat
' a malformed drive prefix (such as "aC:\Work") as relative to the process working directory.
Public Module PanelPath

    Private ReadOnly InvalidChars As Char() = {"<"c, ">"c, """"c, "|"c, "*"c}

    Public Function IsAsciiLetter(ch As Char) As Boolean
        Return (ch >= "A"c AndAlso ch <= "Z"c) OrElse (ch >= "a"c AndAlso ch <= "z"c)
    End Function

    ' True when raw is syntactically valid and full holds its normalized absolute path.
    Public Function TryNormalize(raw As String, ByRef full As String) As Boolean
        full = Nothing
        If String.IsNullOrWhiteSpace(raw) Then Return False
        ' Control chars and Windows-disallowed characters (except '?' in a leading "\\?\" prefix).
        Dim isExtended = raw.StartsWith("\\?\", StringComparison.Ordinal)
        Dim isDevice = raw.StartsWith("\\.\", StringComparison.Ordinal)
        For i = 0 To raw.Length - 1
            Dim ch = raw(i)
            If AscW(ch) < 32 OrElse Array.IndexOf(InvalidChars, ch) >= 0 Then Return False
            If ch = "?"c AndAlso Not (isExtended AndAlso i = 2) Then Return False
        Next
        If isExtended OrElse isDevice Then
            If raw.Length = 4 Then Return False
            If isExtended AndAlso raw.StartsWith("\\?\UNC\", StringComparison.OrdinalIgnoreCase) Then
                Dim rest = raw.Substring(8)
                If rest.Length = 0 OrElse rest.StartsWith("\"c) OrElse rest.StartsWith("/"c) OrElse rest.IndexOf(":"c) >= 0 Then Return False
            Else
                ' Extended/device drive form: \\?\C:, \\?\C:\..., or \\.\C:\...
                If raw.Length < 6 OrElse Not IsAsciiLetter(raw(4)) OrElse raw(5) <> ":"c Then Return False
                If raw.Length > 6 AndAlso raw(6) <> "\"c AndAlso raw(6) <> "/"c Then Return False
                If raw.IndexOf(":"c, 6) >= 0 Then Return False
            End If
        ElseIf raw.StartsWith("\\", StringComparison.Ordinal) OrElse raw.StartsWith("//", StringComparison.Ordinal) Then
            Dim rest = raw.Substring(2)
            If rest.Length = 0 OrElse rest.StartsWith("\"c) OrElse rest.StartsWith("/"c) OrElse rest.IndexOf(":"c) >= 0 Then Return False
        Else
            Dim colon = raw.IndexOf(":"c)
            If colon >= 0 Then
                If colon <> 1 OrElse Not IsAsciiLetter(raw(0)) Then Return False
                If raw.Length > 2 AndAlso raw(2) <> "\"c AndAlso raw(2) <> "/"c Then Return False
                If raw.IndexOf(":"c, 2) >= 0 Then Return False
            End If
        End If
        Try
            full = Path.GetFullPath(raw)
            Return Not String.IsNullOrEmpty(full)
        Catch
            full = Nothing
            Return False
        End Try
    End Function
End Module

' What a timed read came to.
Public Enum ReadOutcome
    Shown = 0          ' the folder was read; its rows are in Result
    Unreadable = 1     ' the folder answered with an error (gone, no access, not a folder)
    NoAnswer = 2       ' the folder did not answer in time
    Superseded = 3     ' a later read replaced this one
End Enum

Public NotInheritable Class TimedReadResult
    Public ReadOnly Property Outcome As ReadOutcome
    Public ReadOnly Property Result As FolderReader.Result
    Public ReadOnly Property Folder As String

    Public Sub New(outcome As ReadOutcome, folder As String, result As FolderReader.Result)
        Me.Outcome = outcome
        Me.Folder = folder
        Me.Result = result
    End Sub
End Class

' A folder read that says "waiting" when it takes long and gives up later; no dispatcher inside,
' so the self-test runs it as it is. The read itself goes on a thread of its own when it gives up:
' a network call that hangs is never waited for by anyone.
Public NotInheritable Class TimedRead

    Public Shared Async Function RunAsync(folder As String,
                                          read As Func(Of String, CancellationToken, FolderReader.Result),
                                          token As CancellationToken,
                                          waitingAfter As TimeSpan, giveUpAfter As TimeSpan,
                                          onWaiting As Action) As Task(Of TimedReadResult)
        Dim work = Task.Factory.StartNew(Function() read(folder, token), token,
                                         TaskCreationOptions.LongRunning, TaskScheduler.Default)
        Dim waitDelay = Task.Delay(waitingAfter, token).ContinueWith(Sub(t)
                                                                     End Sub, TaskScheduler.Default)
        Dim first = Await Task.WhenAny(work, waitDelay).ConfigureAwait(False)
        If first IsNot work Then
            If token.IsCancellationRequested Then
                ObserveLater(work)
                Return New TimedReadResult(ReadOutcome.Superseded, folder, Nothing)
            End If
            onWaiting?.Invoke()
            Dim remaining = giveUpAfter - waitingAfter
            If remaining < TimeSpan.Zero Then remaining = TimeSpan.Zero
            Dim giveUpDelay = Task.Delay(remaining, token).ContinueWith(Sub(t)
                                                                        End Sub, TaskScheduler.Default)
            Dim second = Await Task.WhenAny(work, giveUpDelay).ConfigureAwait(False)
            If second IsNot work Then
                ObserveLater(work)
                If token.IsCancellationRequested Then Return New TimedReadResult(ReadOutcome.Superseded, folder, Nothing)
                Return New TimedReadResult(ReadOutcome.NoAnswer, folder, Nothing)
            End If
        End If
        If token.IsCancellationRequested OrElse work.IsCanceled Then
            ObserveLater(work)
            Return New TimedReadResult(ReadOutcome.Superseded, folder, Nothing)
        End If
        If work.IsFaulted Then Return New TimedReadResult(ReadOutcome.Unreadable, folder, Nothing)
        Dim result = work.Result
        If result Is Nothing Then Return New TimedReadResult(ReadOutcome.Superseded, folder, Nothing)
        If result.ErrorCode <> 0 Then Return New TimedReadResult(ReadOutcome.Unreadable, folder, result)
        Return New TimedReadResult(ReadOutcome.Shown, folder, result)
    End Function

    ' A late read's exception must not surface as an unobserved task exception.
    Private Shared Sub ObserveLater(work As Task)
        work.ContinueWith(Function(t) t.Exception, TaskContinuationOptions.OnlyOnFaulted)
    End Sub

    ' The plain message for a read error code.
    Public Shared Function ErrorText(code As Integer, lang As String) As String
        Select Case code
            Case 5, 86, 1219, 1244, 1326 : Return CommanderText.T("msg.noaccess", lang)
            Case 3, 2 : Return CommanderText.T("msg.gone", lang)
            Case 123, 161 : Return CommanderText.T("msg.invalid", lang)
            Case 53, 67, 64, 1231, 1232, 121, 59, 1722, 2114 : Return CommanderText.T("msg.network", lang)
            Case 21 : Return CommanderText.T("msg.notready", lang)
            Case SecretPlace.Closed : Return CommanderText.T("sec.closed", lang)
            Case ArchivePlace.NoFileDo : Return CommanderText.T("arc.noFileDo", lang)
            Case ArchivePlace.Unreadable : Return CommanderText.T("arc.unreadable", lang)
            Case Else
                Return CommanderText.T("msg.unreadable", lang) & " (" & New ComponentModel.Win32Exception(code).Message & ")"
        End Select
    End Function
End Class

' Ctrl+L: the size of the marked items (or the cursor item), folders counted with all they hold.
Public NotInheritable Class SelectionSize
    Public Property Files As Long
    Public Property Folders As Long
    Public Property Bytes As Long
    Public Property Unreadable As Long

    Public Shared Function Count(folder As String, names As IEnumerable(Of String), token As CancellationToken) As SelectionSize
        Dim s As New SelectionSize()
        Dim pending As New Stack(Of String)()
        For Each name In names
            Dim full = Path.Combine(folder, name)
            If Directory.Exists(full) Then
                s.Folders += 1
                pending.Push(full)
            Else
                Try
                    s.Bytes += New FileInfo(full).Length
                    s.Files += 1
                Catch
                    s.Unreadable += 1
                End Try
            End If
        Next
        Return Walk(s, pending, token)
    End Function

    ' The same count from the panel's rows: a file's size is the one its row shows, and a folder is
    ' answered by FileDO's index when the service is there, else walked. Links are not counted by the
    ' engine, so a tree that holds any is shown to "early" first and then walked for the exact numbers.
    Public Shared Function Count(folder As String, items As IReadOnlyList(Of PanelItem), token As CancellationToken,
                                 Optional fileDoExeResolver As Func(Of String) = Nothing,
                                 Optional early As Action(Of SelectionSize) = Nothing,
                                 Optional indexAvailable As Func(Of Boolean) = Nothing) As SelectionSize
        Dim s As New SelectionSize()
        Dim folders As New List(Of String)()
        Dim engineFolders As New List(Of String)()
        Dim pending As New Stack(Of String)()
        For Each item In items
            If token.IsCancellationRequested Then Return Nothing
            If item.IsParent Then Continue For
            If item.IsMissing Then
                s.Unreadable += 1
                Continue For
            End If
            If Not item.IsFolder Then
                s.Bytes += item.Size
                s.Files += 1
                Continue For
            End If
            Dim full = If(String.IsNullOrEmpty(item.FullPath), Path.Combine(folder, item.Name), item.FullPath)
            If Not Directory.Exists(full) Then
                s.Unreadable += 1
                Continue For
            End If
            folders.Add(full)
            ' A link the user picked is entered by the walk; the engine is not asked about it.
            If (item.Attributes And FileAttributes.ReparsePoint) = 0 AndAlso IsOnFixedDrive(full) Then
                engineFolders.Add(full)
            Else
                s.Folders += 1
                pending.Push(full)
            End If
        Next

        Dim exact = True
        Try
            Dim exe As String = Nothing
            If engineFolders.Count > 0 AndAlso If(indexAvailable, AddressOf IndexServiceAnswers).Invoke() Then
                exe = If(fileDoExeResolver, AddressOf CommandLineRun.FindFileDoCli).Invoke()
            End If
            Dim parents As New Dictionary(Of String, FolderSizeReport)(StringComparer.OrdinalIgnoreCase)
            Dim fromIndex = False
            For i = 0 To engineFolders.Count - 1
                Dim full = engineFolders(i)
                Dim entry As FolderSizeEntry = Nothing
                Dim links As Long = 0
                If Not String.IsNullOrEmpty(exe) Then
                    If i = 0 Then
                        ' The folder itself first: it walks no unpicked neighbour when the index does not hold it.
                        Dim own = FolderSizeFactReader.QueryParentFolderDetails(exe, full, token)
                        If own IsNot Nothing Then
                            entry = own.Total
                            links = own.SkippedLinks
                            fromIndex = own.FromIndex
                        End If
                    ElseIf fromIndex Then
                        Dim parent = Path.GetDirectoryName(full)
                        Dim report As FolderSizeReport = Nothing
                        If Not String.IsNullOrEmpty(parent) AndAlso Not parents.TryGetValue(parent, report) Then
                            report = FolderSizeFactReader.QueryParentFolderDetails(exe, parent, token)
                            parents(parent) = report
                        End If
                        If report IsNot Nothing AndAlso report.Folders.TryGetValue(Path.GetFileName(full), entry) Then
                            links = report.SkippedLinks
                        End If
                    End If
                End If
                If entry Is Nothing OrElse entry.Incomplete Then
                    s.Folders += 1
                    pending.Push(full)
                Else
                    s.Bytes += entry.SizeBytes
                    s.Files += entry.FileCount
                    s.Folders += entry.FolderCount + 1
                    If links <> 0 Then exact = False
                End If
            Next
        Catch ex As OperationCanceledException
            Return Nothing
        End Try

        Dim result = Walk(s, pending, token)
        If result Is Nothing OrElse exact Then Return result
        early?.Invoke(result)
        Return Recount(folder, items, folders, token)
    End Function

    ' The exact recount of the picked rows: files from the rows, every folder walked.
    Private Shared Function Recount(folder As String, items As IReadOnlyList(Of PanelItem), folders As List(Of String),
                                    token As CancellationToken) As SelectionSize
        Dim s As New SelectionSize()
        Dim present As New HashSet(Of String)(folders, StringComparer.Ordinal)
        For Each item In items
            If item.IsParent Then Continue For
            If item.IsMissing Then
                s.Unreadable += 1
            ElseIf Not item.IsFolder Then
                s.Bytes += item.Size
                s.Files += 1
            ElseIf Not present.Contains(If(String.IsNullOrEmpty(item.FullPath), Path.Combine(folder, item.Name), item.FullPath)) Then
                s.Unreadable += 1
            End If
        Next
        s.Folders += folders.Count
        Return Walk(s, New Stack(Of String)(folders), token)
    End Function

    Private Shared Function IsOnFixedDrive(full As String) As Boolean
        If QuickViewContent.IsVirtualPath(full) OrElse full.StartsWith("\\", StringComparison.Ordinal) Then Return False
        Try
            Return New DriveInfo(Path.GetPathRoot(full)).DriveType = DriveType.Fixed
        Catch
            Return False
        End Try
    End Function

    ' True while filedoserv listens on its pipe (servwire.PipeName); without it nothing is asked.
    Friend Shared Function IndexServiceAnswers() As Boolean
        Return WaitNamedPipe("\\.\pipe\FileDOServ", 1)
    End Function

    <Runtime.InteropServices.DllImport("kernel32.dll", EntryPoint:="WaitNamedPipeW",
                                       CharSet:=Runtime.InteropServices.CharSet.Unicode, SetLastError:=True)>
    Private Shared Function WaitNamedPipe(name As String, timeoutMs As Integer) As Boolean
    End Function

    Private Shared Function Walk(s As SelectionSize, pending As Stack(Of String), token As CancellationToken) As SelectionSize
        While pending.Count > 0
            If token.IsCancellationRequested Then Return Nothing
            Dim current = pending.Pop()
            Dim r = FolderReader.Read(current, token)
            If r Is Nothing Then Return Nothing
            If r.ErrorCode <> 0 Then
                s.Unreadable += 1
                Continue While
            End If
            For Each item In r.Items
                If item.IsParent Then Continue For
                ' Links to folders (junctions) are counted as folders but not entered twice.
                If item.IsFolder Then
                    s.Folders += 1
                    If (item.Attributes And FileAttributes.ReparsePoint) = 0 Then pending.Push(Path.Combine(current, item.Name))
                Else
                    s.Files += 1
                    s.Bytes += item.Size
                End If
            Next
        End While
        Return s
    End Function

    Public Function Text(lang As String, culture As Globalization.CultureInfo) As String
        Dim t = String.Format(culture, CommanderText.T("info.size", lang), PanelCounts.SizeText(Bytes, culture),
                              Bytes.ToString("N0", culture), Files, Folders)
        If Unreadable > 0 Then t &= " " & String.Format(culture, CommanderText.T("info.unreadable", lang), Unreadable)
        Return t
    End Function
End Class
