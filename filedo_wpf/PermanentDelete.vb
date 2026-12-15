Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports Microsoft.Win32
Imports Sza.UiKit.Model

' Deleting where Windows keeps no Recycle Bin (FILEDO-0371).
'
' The command moves what it deletes to the Recycle Bin and refuses where it cannot unless the line says
' --permanent. The window asks the question the command asks (cmd/filedo: undo_recycle_windows.go
' CheckVolume, undo_ops.go checkRecyclePreflight), says plainly when the answer is no, and adds
' --permanent only after the person has agreed. Where the answer cannot be had it counts as "kept":
' --permanent is never passed on a guess, the command decides.

' What is known of the drive a deletion would happen on.
Public NotInheritable Class BinVolume
    Public Property Root As String = ""
    Public Property IsNetwork As Boolean
    Public Property IsFixed As Boolean
    Public Property BinAnswers As Boolean     ' the shell reports a Recycle Bin for the drive
    Public Property TurnedOff As Boolean      ' set to delete at once
    Public Property LimitBytes As Long        ' the most one run may put there; 0: nothing
End Class

Public Enum BinAnswer
    Kept
    Network
    NotFixed
    TurnedOff
    TooLarge
End Enum

' The drives one set of files falls on: which cannot keep them and which can.
Public NotInheritable Class BinVerdict
    Public Property Lost As BinVolume = Nothing
    Public Property Why As BinAnswer = BinAnswer.Kept
    Public Property Keeps As BinVolume = Nothing
End Class

Public Module RecycleBin

    ' The self-test's drives: a path to what is known of its drive, Nothing for "cannot tell".
    Friend VolumeForTest As Func(Of String, BinVolume) = Nothing

    Public Function Answer(volume As BinVolume, bytes As Long) As BinAnswer
        If volume Is Nothing Then Return BinAnswer.Kept
        If volume.IsNetwork Then Return BinAnswer.Network
        If Not volume.IsFixed Then Return BinAnswer.NotFixed
        If Not volume.BinAnswers OrElse volume.TurnedOff OrElse volume.LimitBytes <= 0 Then Return BinAnswer.TurnedOff
        If bytes > volume.LimitBytes Then Return BinAnswer.TooLarge
        Return BinAnswer.Kept
    End Function

    ' Every file with its size; a size below 0 is counted here (a folder about to be sealed), and 0 is
    ' "not known before the run". The sizes of one drive are added up, as the command adds them.
    Public Function Judge(files As IEnumerable(Of KeyValuePair(Of String, Long))) As BinVerdict
        Dim seen As New Dictionary(Of String, BinVolume)(StringComparer.OrdinalIgnoreCase)
        Dim drives As New Dictionary(Of String, BinVolume)(StringComparer.OrdinalIgnoreCase)
        Dim bytes As New Dictionary(Of String, Long)(StringComparer.OrdinalIgnoreCase)
        For Each f In files
            Dim volume = VolumeOf(f.Key, seen)
            Dim size = f.Value
            If size < 0 Then size = If(Answer(volume, 0) = BinAnswer.Kept, SizeOnDisk(f.Key), 0L)
            Dim root = If(volume Is Nothing, "", volume.Root)
            drives(root) = volume
            Dim sum As Long = 0
            bytes.TryGetValue(root, sum)
            bytes(root) = sum + size
        Next

        Dim verdict As New BinVerdict()
        For Each pair In drives
            Dim why = Answer(pair.Value, bytes(pair.Key))
            If why = BinAnswer.Kept Then
                verdict.Keeps = If(pair.Value, New BinVolume With {.Root = pair.Key})
            ElseIf verdict.Lost Is Nothing Then
                verdict.Lost = pair.Value
                verdict.Why = why
            End If
        Next
        Return verdict
    End Function

    Private Function VolumeOf(path As String, seen As Dictionary(Of String, BinVolume)) As BinVolume
        If VolumeForTest IsNot Nothing Then Return VolumeForTest(path)
        Try
            Dim full = WithoutDevicePrefix(IO.Path.GetFullPath(path))
            If full.StartsWith("\\", StringComparison.Ordinal) Then
                Return New BinVolume With {.Root = IO.Path.GetPathRoot(full), .IsNetwork = True}
            End If
            Dim buffer(1023) As Char
            If Not GetVolumePathName(full, buffer, buffer.Length) Then Return Nothing
            Dim root = UpToNull(buffer)
            Dim known As BinVolume = Nothing
            If Not seen.TryGetValue(root, known) Then
                known = ReadDrive(root)
                seen(root) = known
            End If
            Return known
        Catch ex As Exception
            ShellLog.Write("read the Recycle Bin of a drive", ex)
            Return Nothing
        End Try
    End Function

    Private Function ReadDrive(root As String) As BinVolume
        Const DriveNoRoot As UInteger = 1
        Const DriveFixed As UInteger = 3
        Const DriveRemote As UInteger = 4
        Dim kind = GetDriveType(root)
        If kind <= DriveNoRoot Then Return Nothing
        Dim volume As New BinVolume With {.Root = root, .IsFixed = (kind = DriveFixed), .IsNetwork = (kind = DriveRemote)}
        If Not volume.IsFixed Then Return volume

        Dim info As New ShQueryRbInfo With {.cbSize = Marshal.SizeOf(Of ShQueryRbInfo)()}
        volume.BinAnswers = (SHQueryRecycleBin(root, info) = 0)
        If Not volume.BinAnswers Then Return volume

        Dim limit As Long = -1
        Dim guid = VolumeGuid(root)
        If guid <> "" Then
            Using key = Registry.CurrentUser.OpenSubKey("Software\Microsoft\Windows\CurrentVersion\Explorer\BitBucket\Volume\" & guid)
                If key IsNot Nothing Then
                    If DwordOf(key.GetValue("NukeOnDelete")) > 0 Then
                        volume.TurnedOff = True
                        Return volume
                    End If
                    Dim megabytes = DwordOf(key.GetValue("MaxCapacity"))
                    If megabytes = 0 Then Return volume
                    If megabytes > 0 Then limit = megabytes * 1024L * 1024L
                End If
            End Using
        End If
        If limit <= 0 Then
            ' Windows' own default: a tenth of the first 40 GiB, a twentieth of the rest.
            Dim available As ULong, total As ULong, free As ULong
            If Not GetDiskFreeSpaceEx(root, available, total, free) OrElse total = 0UL Then Return Nothing
            Const FortyGiB As Long = 40L * 1024L * 1024L * 1024L
            Dim size = CLng(total)
            limit = If(size <= FortyGiB, size \ 10, FortyGiB \ 10 + (size - FortyGiB) \ 20)
        End If
        volume.LimitBytes = limit
        Return volume
    End Function

    ' -1: the value is not there.
    Private Function DwordOf(value As Object) As Long
        If value Is Nothing Then Return -1
        Return Convert.ToInt64(value) And &HFFFFFFFFL
    End Function

    Private Function VolumeGuid(root As String) As String
        Dim buffer(127) As Char
        If Not GetVolumeNameForVolumeMountPoint(root, buffer, buffer.Length) Then Return ""
        Dim name = UpToNull(buffer)
        Dim open = name.IndexOf("{"c)
        Dim close = name.IndexOf("}"c)
        Return If(open >= 0 AndAlso close > open, name.Substring(open, close - open + 1), "")
    End Function

    Private Function UpToNull(buffer As Char()) As String
        Dim at = Array.IndexOf(buffer, ChrW(0))
        Return New String(buffer, 0, If(at < 0, buffer.Length, at))
    End Function

    Private Function WithoutDevicePrefix(path As String) As String
        If path.StartsWith("\\?\UNC\", StringComparison.OrdinalIgnoreCase) Then Return "\\" & path.Substring(8)
        If path.StartsWith("\\?\", StringComparison.Ordinal) AndAlso path.Length >= 6 AndAlso path(5) = ":"c Then Return path.Substring(4)
        Return path
    End Function

    Private Function SizeOnDisk(path As String) As Long
        Try
            If File.Exists(path) Then Return New FileInfo(path).Length
            If Not Directory.Exists(path) Then Return 0
            Dim walk As New EnumerationOptions With {
                .RecurseSubdirectories = True, .IgnoreInaccessible = True, .AttributesToSkip = FileAttributes.ReparsePoint}
            Dim total As Long = 0
            For Each f In New DirectoryInfo(path).EnumerateFiles("*", walk)
                total += f.Length
            Next
            Return total
        Catch ex As Exception
            ShellLog.Write("count what a deletion holds", ex)
            Return 0
        End Try
    End Function

    <StructLayout(LayoutKind.Sequential)>
    Private Structure ShQueryRbInfo
        Public cbSize As Integer
        Public Size As Long
        Public Items As Long
    End Structure

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode, EntryPoint:="SHQueryRecycleBinW")>
    Private Function SHQueryRecycleBin(rootPath As String, ByRef info As ShQueryRbInfo) As Integer
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, EntryPoint:="GetDriveTypeW")>
    Private Function GetDriveType(rootPath As String) As UInteger
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, EntryPoint:="GetVolumePathNameW")>
    Private Function GetVolumePathName(fileName As String, <Out> volumePath As Char(), length As Integer) As Boolean
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, EntryPoint:="GetVolumeNameForVolumeMountPointW")>
    Private Function GetVolumeNameForVolumeMountPoint(mountPoint As String, <Out> volumeName As Char(), length As Integer) As Boolean
    End Function

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, EntryPoint:="GetDiskFreeSpaceExW")>
    Private Function GetDiskFreeSpaceEx(directory As String, ByRef available As ULong, ByRef total As ULong, ByRef free As ULong) As Boolean
    End Function

End Module

Public Enum DeleteKind
    Compare
    Duplicates
    Secure
    Unsecure
End Enum

' One set of files a run may delete. A compare has one set for each folder it deletes from, and the
' command can be told to keep to one of them.
Public NotInheritable Class BinSide
    Public Property Side As String = ""    ' compare: "source" or "target"
    Public Property Folder As String = ""  ' what the question names
    Public ReadOnly Files As New List(Of KeyValuePair(Of String, Long))()
    Public Property Verdict As BinVerdict = Nothing
End Class

' What a run of the window is about to delete.
Public NotInheritable Class BinRequest
    Public Property Kind As DeleteKind
    Public Property Bytes As Long          ' duplicates: what the copies hold
    Public ReadOnly Sides As New List(Of BinSide)()

    ' Reads the drives and touches no control, so it may run off the UI thread.
    Public Sub Judge()
        For Each side In Sides
            side.Verdict = RecycleBin.Judge(side.Files)
        Next
    End Sub
End Class

Public Module PermanentDelete

    Public Const Flag As String = "--permanent"

    ' The arguments the run starts with: the same where the Recycle Bin keeps the files, with
    ' --permanent after the person agreed where it cannot, Nothing when the run must not start.
    ' request.Judge has run. ask shows a question and returns the index of the answer.
    Public Function Settle(args As List(Of String), request As BinRequest, dict As Dictionary(Of String, String),
                           ask As Func(Of QuestionDialog, Integer)) As List(Of String)
        Dim lost = request.Sides.Where(Function(s) s.Verdict IsNot Nothing AndAlso s.Verdict.Lost IsNot Nothing).ToList()
        If lost.Count = 0 Then Return args

        ' One set spread over drives of both kinds: --permanent would skip a Recycle Bin that works.
        Dim split = lost.FirstOrDefault(Function(s) s.Verdict.Keeps IsNot Nothing)
        If split IsNot Nothing Then
            ask(DestructiveDialogs.DeleteOnMixedDrives(dict, split.Verdict.Lost.Root, split.Verdict.Keeps.Root))
            Return Nothing
        End If

        Dim gone = lost(0)
        Dim why = Reason(dict, gone.Verdict)
        Dim result As New List(Of String)(args)

        If lost.Count < request.Sides.Count Then
            ' Two folders, one with a Recycle Bin: this run works on one of them.
            Dim kept = request.Sides.First(Function(s) Not lost.Contains(s))
            Select Case ask(DestructiveDialogs.DeleteOneSide(dict, why, kept.Folder, kept.Side, gone.Side))
                Case 0
                    KeepTo(result, kept.Side)
                Case 1
                    KeepTo(result, gone.Side)
                    result.Add(Flag)
                Case Else
                    Return Nothing
            End Select
            Return result
        End If

        Dim what As String
        Select Case request.Kind
            Case DeleteKind.Duplicates
                what = Fill(dict, "shell_nobin_dup_fmt", gone.Files.Count, DuplicatePreviewPlan.FormatBytes(request.Bytes))
            Case DeleteKind.Compare
                what = Fill(dict, "shell_nobin_cmp_fmt", String.Join(", ", request.Sides.Select(Function(s) s.Folder)))
            Case DeleteKind.Secure
                what = Fill(dict, "shell_nobin_secure_fmt", gone.Folder)
            Case Else
                what = Fill(dict, "shell_nobin_unsecure_fmt", gone.Folder)
        End Select
        If ask(DestructiveDialogs.DeleteWithoutBin(dict, why, what)) <> 0 Then Return Nothing
        result.Add(Flag)
        Return result
    End Function

    ' "del old" becomes "del old source": the side follows the mode.
    Private Sub KeepTo(args As List(Of String), side As String)
        Dim at = args.IndexOf("del")
        If at >= 0 AndAlso at + 1 < args.Count Then args.Insert(at + 2, side)
    End Sub

    Private Function Reason(dict As Dictionary(Of String, String), verdict As BinVerdict) As String
        Dim key As String
        Select Case verdict.Why
            Case BinAnswer.Network : key = "shell_nobin_network"
            Case BinAnswer.NotFixed : key = "shell_nobin_drive"
            Case BinAnswer.TooLarge : key = "shell_nobin_large"
            Case Else : key = "shell_nobin_off"
        End Select
        Return Fill(dict, key, verdict.Lost.Root)
    End Function

    Private Function Fill(dict As Dictionary(Of String, String), key As String, ParamArray values As Object()) As String
        Dim v As String = Nothing
        If dict Is Nothing OrElse Not dict.TryGetValue(key, v) Then v = Localization.T(key)
        Return Localization.Format(Localization.Multiline(v), values)
    End Function

End Module
