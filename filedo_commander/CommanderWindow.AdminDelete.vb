Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Security.Principal

' Delete as administrator (FILEDO-0590). A delete that ends refused for permission (exit 12) offers one more
' run of "filedo delete" with administrator rights over the items still there: a button on the run line,
' one Windows prompt, never by itself. The elevated FileDO gets its paths on the command line only: a list
' or chain file lies where any program of the user could rewrite it while the prompt is up.
' Undo as administrator (FILEDO-0597): an undo refused the same way offers "filedo undo <n>" elevated.
' FileDO reads that run's journal from the user's profile, as it does when started elevated by hand.

' One item as it was when the offer was made; a different one under the same path is left alone.
Friend NotInheritable Class AdminItem
    Public Property FullPath As String
    Public Property Created As DateTime
    Public Property Written As DateTime
    Public Property Length As Long
End Class

Friend NotInheritable Class AdminDelete

    Public Const PermissionExit As Integer = 12
    ' CreateProcess takes 32,767 characters; the program, the events and stop paths need their share.
    Public Const ArgumentsLimit As Integer = 30000

    ' Whether this ending, on this machine, gets the offer at all. exeFolder is FileDO's: the folder rule of
    ' "Restart as administrator" holds (never a folder a standard user can write, never the Store build).
    Public Shared Function Allowed(kind As RunKind, state As String, exitCode As Integer, exeFolder As String,
                                   elevated As Boolean, storeBuild As Boolean, limitedToken As Boolean) As Boolean
        If kind <> RunKind.Delete AndAlso kind <> RunKind.DeleteNow AndAlso kind <> RunKind.Undo Then Return False
        If state <> "failed" OrElse exitCode <> PermissionExit Then Return False
        ' Only an account that elevates as itself keeps its own Recycle Bin and undo record.
        If Not limitedToken Then Return False
        Return CommanderPlace.AdminRefusal(exeFolder, elevated, storeBuild) Is Nothing
    End Function

    ' The items still there that an elevated delete can reach; nothing when a link is among them (FileDO
    ' refuses links elevated too). Network paths are left out: the elevated process has no mapped drives.
    Public Shared Function Snapshot(paths As IEnumerable(Of String)) As List(Of AdminItem)
        Dim result As New List(Of AdminItem)()
        For Each p In paths
            Try
                If IsNetwork(p) Then Continue For
                Dim item = Stamp(p)
                If item Is Nothing Then Continue For
                If (File.GetAttributes(p) And FileAttributes.ReparsePoint) <> 0 Then Return New List(Of AdminItem)()
                result.Add(item)
            Catch
                ' An item that cannot be looked at is not part of the offer.
            End Try
        Next
        Return result
    End Function

    ' The paths of the snapshot that still name the same thing.
    Public Shared Function Unchanged(items As IEnumerable(Of AdminItem)) As List(Of String)
        Dim result As New List(Of String)()
        For Each item In items
            Try
                Dim now = Stamp(item.FullPath)
                If now IsNot Nothing AndAlso now.Created = item.Created AndAlso now.Written = item.Written AndAlso
                   now.Length = item.Length Then result.Add(item.FullPath)
            Catch
            End Try
        Next
        Return result
    End Function

    Private Shared Function Stamp(p As String) As AdminItem
        Dim info As FileSystemInfo = If(Directory.Exists(p), CType(New DirectoryInfo(p), FileSystemInfo), New FileInfo(p))
        If Not info.Exists Then Return Nothing
        Dim asFile = TryCast(info, FileInfo)
        Return New AdminItem() With {.FullPath = p, .Created = info.CreationTimeUtc, .Written = info.LastWriteTimeUtc,
                                     .Length = If(asFile Is Nothing, 0L, asFile.Length)}
    End Function

    Private Shared Function IsNetwork(p As String) As Boolean
        If p.StartsWith("\\", StringComparison.Ordinal) Then Return True
        Dim root = Path.GetPathRoot(p)
        Return String.IsNullOrEmpty(root) OrElse New DriveInfo(root).DriveType = DriveType.Network
    End Function

    ' The delete itself, marked to run elevated; Nothing when there is nothing left or the line is too long.
    Public Shared Function Plan(paths As IList(Of String), permanently As Boolean, store As RunStore) As RunPlan
        If paths.Count = 0 Then Return Nothing
        Dim result = RunPlanner.Delete(paths, permanently)
        result.AsAdministrator = True
        ' The events and stop files get their real names at the start; a longer stand-in measures the line.
        Dim standIn = store.PathOf(New String("0"c, 48), ".events.jsonl")
        If ArgQuoting.JoinArgs(result.Arguments("", standIn, standIn)).Length > ArgumentsLimit Then Return Nothing
        Return result
    End Function

    ' The undo of FileDO's run by its number, marked to run elevated.
    Public Shared Function UndoPlan(fileDoRun As Long) As RunPlan
        Dim result = RunPlanner.Undo(fileDoRun)
        result.Steps.Add({"undo", fileDoRun.ToString(Globalization.CultureInfo.InvariantCulture)})
        result.AsAdministrator = True
        Return result
    End Function

    ' The "restoredCount" of the run's result event; Nothing when it gave none.
    Public Shared Function Restored(eventsFile As String) As Long?
        Dim found As Long? = Nothing
        Try
            If Not File.Exists(eventsFile) Then Return found
            Using stream As New FileStream(eventsFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using reader As New StreamReader(stream)
                    Dim line = reader.ReadLine()
                    While line IsNot Nothing
                        Try
                            Dim node = Text.Json.Nodes.JsonNode.Parse(line)
                            If String.Equals(CStr(node?("kind")), "result", StringComparison.Ordinal) Then
                                Dim count = node("data")?("numbers")?("restoredCount")
                                If count IsNot Nothing Then found = count.GetValue(Of Long)()
                            End If
                        Catch
                        End Try
                        line = reader.ReadLine()
                    End While
                End Using
            End Using
        Catch
        End Try
        Return found
    End Function

    ' Windows asks for consent; the elevated console stays hidden and nothing is redirected (the result is
    ' read from the events file and the exit code).
    Public Shared Function StartInfo(exe As String, arguments As IEnumerable(Of String)) As ProcessStartInfo
        Return New ProcessStartInfo(exe) With {
            .UseShellExecute = True, .Verb = "runas", .WindowStyle = ProcessWindowStyle.Hidden,
            .Arguments = ArgQuoting.JoinArgs(arguments), .WorkingDirectory = Path.GetDirectoryName(exe)
        }
    End Function

    ' The exit code a job's run card holds; pending while the card is there and the run has not marked it yet.
    Public Shared Function CardExit(cardFile As String, ByRef pending As Boolean) As Integer
        pending = False
        Try
            If Not File.Exists(cardFile) Then Return -1
            Using stream As New FileStream(cardFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Dim node = Text.Json.Nodes.JsonNode.Parse(stream)
                Dim code = node?("exitCode")
                If code IsNot Nothing Then Return code.GetValue(Of Integer)()
            End Using
        Catch
        End Try
        pending = True
        Return -1
    End Function

    ' True for an administrator's filtered token (UAC): consent raises the same account.
    Public Shared Function HasLimitedToken() As Boolean
        Try
            Using id = WindowsIdentity.GetCurrent()
                Dim kind = 0
                Dim returned = 0
                Const tokenElevationType As Integer = 18
                Const limited As Integer = 3
                Return GetTokenInformation(id.Token, tokenElevationType, kind, 4, returned) AndAlso kind = limited
            End Using
        Catch
            Return False
        End Try
    End Function

    <DllImport("advapi32.dll", SetLastError:=True)>
    Private Shared Function GetTokenInformation(token As IntPtr, infoClass As Integer, ByRef info As Integer,
                                                length As Integer, ByRef returned As Integer) As Boolean
    End Function
End Class

Partial Public NotInheritable Class CommanderWindow

    Private _runAdmin As Button
    Private _adminItems As List(Of AdminItem)
    Private _adminPermanently As Boolean
    ' The FileDO run the offered undo takes back; 0 = the offer is not an undo.
    Private _adminUndo As Long

    ' Shows the button when this ending gets the offer, hides it otherwise. Called wherever the run line
    ' takes the text of another run.
    Private Sub OfferAsAdmin(record As RunRecord, sources As IList(Of String))
        HideHolderOffer()
        _adminItems = Nothing
        _adminUndo = 0
        If record IsNot Nothing AndAlso sources IsNot Nothing Then
            Dim exe = FileDoExe()
            If Not String.IsNullOrEmpty(exe) AndAlso
               AdminDelete.Allowed(record.Kind, record.State, record.ExitCode.GetValueOrDefault(), Path.GetDirectoryName(exe),
                                   CommanderPlace.IsElevated(), CommanderPlace.IsStoreBuild(), AdminDelete.HasLimitedToken()) Then
                If record.Kind = RunKind.Undo Then
                    _adminUndo = record.UndoOf
                Else
                    Dim items = AdminDelete.Snapshot(sources)
                    Dim permanently = record.Kind = RunKind.DeleteNow
                    If AdminDelete.Plan(items.Select(Function(i) i.FullPath).ToList(), permanently, _runStore) IsNot Nothing Then
                        _adminItems = items
                        _adminPermanently = permanently
                    End If
                End If
            End If
        End If
        _runAdmin.Content = TT(If(_adminUndo > 0, "run.asAdmin.undo", "run.asAdmin"))
        _runAdmin.Visibility = If(_adminItems Is Nothing AndAlso _adminUndo <= 0, Visibility.Collapsed, Visibility.Visible)
    End Sub

    ' The press is the consent; Windows asks once for the whole run.
    Private Sub RunAsAdmin()
        If _adminItems Is Nothing AndAlso _adminUndo <= 0 Then Return
        If _run IsNot Nothing Then
            ShowNote(ActiveHost, TT("run.busy"))
            Return
        End If
        If _adminUndo > 0 Then
            Dim number = _adminUndo
            StartRun(AdminDelete.UndoPlan(number),
                     Sub(r)
                         If r.State <> "done" Then Return
                         ' Ctrl+Z must not offer the run that is taken back now.
                         For Each taken In _runStore.All().Where(Function(x) x.FileDoRun = number AndAlso x.Undoable)
                             taken.State = "undone"
                             _runStore.Save(taken)
                         Next
                     End Sub)
            Return
        End If
        Dim plan = AdminDelete.Plan(AdminDelete.Unchanged(_adminItems), _adminPermanently, _runStore)
        If plan Is Nothing Then
            OfferAsAdmin(Nothing, Nothing)
            ShowNote(ActiveHost, TT("run.asAdmin.gone"))
            Return
        End If
        StartRun(plan)
    End Sub
End Class
