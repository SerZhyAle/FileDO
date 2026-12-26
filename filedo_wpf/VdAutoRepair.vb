Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json

' Automatic repair of virtual disks (FILEDO-1428): the two settings shared with filedo.exe in
' <state>\vd-auto-repair.json, and the exclusions of FDD-BEHAVIOUR section 13.A.4 as the window sees them.
Public Module VdAutoRepair

    Public Const RecoveryKind As String = "auto_repair"
    Private Const FileName As String = "vd-auto-repair.json"
    Private Const MountKey As String = "repair_on_mount"
    Private Const SightKey As String = "repair_on_sight"

    Public NotInheritable Class Settings
        Public RepairOnMount As Boolean = True
        Public RepairOnSight As Boolean = False
    End Class

    ' The state root as statedir.Dir finds it.
    Private Function SettingsPath() As String
        Dim over = Environment.GetEnvironmentVariable("FILEDO_STATE_DIR")
        Dim root = If(Not String.IsNullOrEmpty(over), over,
                      Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "FileDO", "state"))
        Return Path.Combine(root, FileName)
    End Function

    ' A missing, unreadable or damaged file means the defaults, as in filedo.exe.
    Public Function Load() As Settings
        Try
            Dim target = SettingsPath()
            If Not File.Exists(target) Then Return New Settings()
            Using doc = JsonDocument.Parse(File.ReadAllText(target))
                If doc.RootElement.ValueKind <> JsonValueKind.Object Then Return New Settings()
                Dim s As New Settings()
                Dim el As JsonElement
                If doc.RootElement.TryGetProperty(MountKey, el) Then s.RepairOnMount = el.GetBoolean()
                If doc.RootElement.TryGetProperty(SightKey, el) Then s.RepairOnSight = el.GetBoolean()
                Return s
            End Using
        Catch ex As Exception
            ShellLog.Write("read the auto-repair settings", ex)
            Return New Settings()
        End Try
    End Function

    Public Sub SetRepairOnMount(value As Boolean)
        Dim s = Load()
        s.RepairOnMount = value
        Save(s)
    End Sub

    Public Sub SetRepairOnSight(value As Boolean)
        Dim s = Load()
        s.RepairOnSight = value
        Save(s)
    End Sub

    Private Sub Save(s As Settings)
        Try
            Dim target = SettingsPath()
            Directory.CreateDirectory(Path.GetDirectoryName(target))
            Dim body = JsonSerializer.Serialize(New Dictionary(Of String, Boolean) From {
                {MountKey, s.RepairOnMount}, {SightKey, s.RepairOnSight}})
            Dim temp = target & ".tmp-" & Environment.ProcessId.ToString()
            File.WriteAllText(temp, body)
            File.Move(temp, target, overwrite:=True)
        Catch ex As Exception
            ShellLog.Write("write the auto-repair settings", ex)
        End Try
    End Sub

    Public Function Failed(r As DiskRecord) As Boolean
        Return r IsNot Nothing AndAlso r.Recovery IsNot Nothing AndAlso
               r.Recovery.Kind = RecoveryKind AndAlso r.Recovery.State = "failed"
    End Function

    ' What no automatic check touches, however it was asked for.
    Private Function Excluded(r As DiskRecord) As Boolean
        Return r Is Nothing OrElse r.IsImage OrElse r.IsPartition OrElse r.SaveInProgress OrElse Failed(r) OrElse
               String.Equals(r.Profile, "sealed", StringComparison.OrdinalIgnoreCase) OrElse
               (r.IsShared AndAlso r.ShareReadOnly)
    End Function

    ' True when the mount itself runs the check, so the unclean question is not asked.
    Public Function ChecksAtMount(r As DiskRecord, s As Settings) As Boolean
        Return s IsNot Nothing AndAlso s.RepairOnMount AndAlso Not Excluded(r)
    End Function

    ' Repair on sight: an idle, unmounted, unclean container nobody holds. An encrypted one is left
    ' alone: its password is never asked for only to repair.
    Public Function EligibleOnSight(r As DiskRecord, state As DiskRowState) As Boolean
        If Excluded(r) OrElse state <> DiskRowState.Unclean Then Return False
        If r.IsMounted OrElse r.IsHeldByFMS OrElse r.Protection = DiskProtection.Encrypted Then Return False
        Return Not (r.IsShared AndAlso (r.SharedState = "open" OrElse r.SharedState = "opening" OrElse r.SharedState = "closing"))
    End Function

End Module
