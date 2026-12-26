Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.RegularExpressions
Imports System.Threading.Tasks
Imports System.Windows.Input
Imports Sza.UiKit.Model

' Pure WPF domain models for Disk Manager: snapshot reader, state matrix, glyph vocabulary,
' command builders, sharing planner, autostart wording, and keyboard shortcut table.

Public Enum DiskProtection
    Unknown
    Obfuscated
    Encrypted
End Enum

Public NotInheritable Class ContainerFacts
    Public Property Path As String = ""
    Public Property Read As Boolean = False
    Public Property Protection As DiskProtection = DiskProtection.Unknown
    Public Property Profile As String = ""
    Public Property Clean As Boolean? = Nothing
    Public Property LastGoodSave As String = ""
    Public Property MountedLetter As String = ""

    Public ReadOnly Property IsMounted As Boolean
        Get
            Return MountedLetter <> ""
        End Get
    End Property

    Public Shared Function Unknown(path As String) As ContainerFacts
        Return New ContainerFacts With {.Path = If(path, "")}
    End Function

    Public Shared Function Parse(path As String, output As String, exitCode As Integer) As ContainerFacts
        Dim f = Unknown(path)
        If String.IsNullOrEmpty(output) Then Return f
        For Each raw In output.Split(New String() {vbCrLf, vbLf}, StringSplitOptions.None)
            Dim line = raw.Trim()
            Dim colon = line.IndexOf(":"c)
            If colon <= 0 Then Continue For
            Dim key = line.Substring(0, colon).Trim().ToLowerInvariant()
            Dim value = line.Substring(colon + 1).Trim()
            Select Case key
                Case "protection"
                    Dim first = value.Split(New Char() {" "c, "("c}, StringSplitOptions.RemoveEmptyEntries).FirstOrDefault()
                    Select Case If(first, "").ToLowerInvariant()
                        Case "obfuscated" : f.Protection = DiskProtection.Obfuscated
                        Case "encrypted" : f.Protection = DiskProtection.Encrypted
                    End Select
                Case "profile"
                    f.Profile = value
                Case "closed clean"
                    If value.StartsWith("yes", StringComparison.OrdinalIgnoreCase) Then
                        f.Clean = True
                    ElseIf value.StartsWith("no", StringComparison.OrdinalIgnoreCase) Then
                        f.Clean = False
                    End If
                Case "last good save"
                    f.LastGoodSave = value
                Case "mounted now"
                    If TargetPath.IsDriveToken(value.TrimEnd("\"c)) Then f.MountedLetter = value.TrimEnd("\"c).ToUpperInvariant()
            End Select
        Next
        f.Read = (exitCode = 0 AndAlso f.Protection <> DiskProtection.Unknown)
        Return f
    End Function
End Class

Public NotInheritable Class DiskOptions
    Public Property ShareOn As Boolean = True
    Public Property Size As String = ""
    Public Property Profile As String = "plain"
    Public Property Label As String = ""
    Public Property FileSystem As String = "ntfs"
    Public Property [ReadOnly] As Boolean = False
    Public Property Letter As String = ""
    Public Property Force As Boolean = False
    Public Property NoSave As Boolean = False
    Public Property Wipe As Boolean = False
    Public Property Repair As Boolean = False
    Public Property NoPass As Boolean = False
    Public Property ExportForm As String = "raw"
    Public Property Dest As String = ""
    Public Property AutoOn As Boolean = True
    Public Property Remember As Boolean = True
    Public Property GuardOn As Boolean = True
    Public Property Name As String = ""
    Public Property ShowMounted As Boolean = False
    Public Property HasCredential As Boolean = False
    Public Property HasNewCredential As Boolean = False
    Public Property Protection As DiskProtection = DiskProtection.Unknown
End Class

Public NotInheritable Class DiskRecoveryState
    Public Property Kind As String = ""
    Public Property State As String = ""
    Public Property Check As String = ""
    Public Property At As DateTimeOffset? = Nothing
    Public Property Attempts As Integer = 0
    Public Property Reason As String = ""
    Public Property ReportTail As String = ""
End Class

Public NotInheritable Class DiskRecord
    Public Property Kind As String = "container"
    Public Property Name As String = ""
    Public Property Path As String = ""
    Public Property ContainerId As String = ""
    Public Property Registered As Boolean = False
    Public Property FileState As String = "ok"
    Public Property FileError As String = ""
    Public Property Profile As String = ""
    Public Property Protection As DiskProtection = DiskProtection.Unknown
    Public Property LogicalSize As Long = 0
    Public Property Clean As Boolean? = Nothing
    Public Property SaveInProgress As Boolean = False
    Public Property LastGoodSave As DateTimeOffset? = Nothing
    Public Property AutoMount As Boolean = False
    Public Property Letter As String = ""
    Public Property [ReadOnly] As Boolean = False
    Public Property MountedAt As DateTimeOffset? = Nothing
    Public Property ServerAlive As Boolean = False
    Public Property HasRam As Boolean = False
    Public Property RamDirty As Long = 0
    Public Property RamSaving As Boolean = False
    Public Property RamLastGoodSave As DateTimeOffset? = Nothing
    Public Property RamSaveError As String = ""
    Public Property [Shared] As Boolean = False
    Public Property RootName As String = ""
    Public Property Holder As String = "none"
    Public Property SharedState As String = ""
    Public Property Autostart As Boolean = False
    Public Property HasStoredKey As Boolean = False
    Public Property OpenHandles As Integer = 0
    Public Property ShareReadOnly As Boolean = False
    Public Property Carrier As String = "file"
    Public Property Locator As String = ""
    Public Property PartitionPlace As String = ""
    Public Property PartitionDetail As String = ""
    Public Property Recovery As DiskRecoveryState = Nothing
    Public Property ReconnectedAt As DateTimeOffset? = Nothing

    Public ReadOnly Property IsPartition As Boolean
        Get
            Return String.Equals(Carrier, "partition", StringComparison.Ordinal)
        End Get
    End Property

    Public ReadOnly Property Target As String
        Get
            If IsPartition Then Return If(Name <> "", Name, Locator)
            Return Path
        End Get
    End Property

    Public ReadOnly Property IsShared As Boolean
        Get
            Return [Shared]
        End Get
    End Property

    Public ReadOnly Property IsHeldByFMS As Boolean
        Get
            Return String.Equals(Holder, "fms-service", StringComparison.Ordinal) OrElse
                   String.Equals(Holder, "fms-session", StringComparison.Ordinal)
        End Get
    End Property

    Public ReadOnly Property IsImage As Boolean
        Get
            Return String.Equals(Kind, "image", StringComparison.Ordinal)
        End Get
    End Property

    Public ReadOnly Property IsMounted As Boolean
        Get
            Return Letter <> ""
        End Get
    End Property

    Public ReadOnly Property IsRam As Boolean
        Get
            Return String.Equals(Profile, "ram", StringComparison.OrdinalIgnoreCase)
        End Get
    End Property

    Public ReadOnly Property Key As String
        Get
            If IsImage Then Return "image:" & Path.ToLowerInvariant()
            If ContainerId <> "" Then Return "id:" & ContainerId.ToLowerInvariant()
            If IsPartition Then Return "loc:" & Locator.ToLowerInvariant()
            Return "path:" & Path.ToLowerInvariant()
        End Get
    End Property

    Public ReadOnly Property BaseName As String
        Get
            If Name <> "" Then Return Name
            If IsPartition Then Return Locator
            Dim p = If(Path, "")
            Dim slash = Math.Max(p.LastIndexOf("\"c), p.LastIndexOf("/"c))
            Dim file = p.Substring(slash + 1)
            Dim dot = file.LastIndexOf("."c)
            Return If(dot > 0, file.Substring(0, dot), file)
        End Get
    End Property

    Public ReadOnly Property ImageFormat As String
        Get
            Dim dot = Path.LastIndexOf("."c)
            If dot < 0 OrElse dot < Path.LastIndexOf("\"c) Then Return ""
            Return Path.Substring(dot + 1).ToLowerInvariant()
        End Get
    End Property
End Class

Public NotInheritable Class DiskGuardRunRow
    Public Property Name As String = ""
    Public Property Path As String = ""
    Public Property Action As String = ""
    Public Property Outcome As String = ""
    Public Property Reason As String = ""
    Public Property BytesSaved As Long = 0
End Class

Public NotInheritable Class DiskGuardState
    Public Property Installed As Boolean = False
    Public Property Running As Boolean = False
    Public Property LastRun As DateTimeOffset? = Nothing
    Public Property Ended As String = ""
    Public ReadOnly Property Containers As New List(Of DiskGuardRunRow)()

    Public ReadOnly Property HasLeftovers As Boolean
        Get
            Return Containers.Any(Function(r) r.Outcome <> "saved" AndAlso r.Outcome <> "unmounted")
        End Get
    End Property
End Class

Public NotInheritable Class DiskSnapshot
    Public Const Schema As String = "filedo.vd-status"
    Public Const KnownVersion As Integer = 1

    Public Property Version As Integer = 0
    Public Property At As DateTimeOffset? = Nothing
    Public Property Packaged As Boolean = False
    Public Property TransportReady As Boolean = False
    Public Property InitiatorService As String = ""
    Public Property TransportReason As String = ""
    Public Property FMSAvailability As String = "unknown"
    Public Property FMSMode As String = "unknown"
    Public Property Guard As DiskGuardState = Nothing
    Public ReadOnly Property Disks As New List(Of DiskRecord)()

    Public ReadOnly Property MountedCount As Integer
        Get
            Return Disks.Where(Function(d) d.IsMounted).Count()
        End Get
    End Property

    Public Shared Function Parse(output As String, ByRef problem As String) As DiskSnapshot
        problem = ""
        Dim line As String = Nothing
        For Each raw In If(output, "").Split(New String() {vbCrLf, vbLf}, StringSplitOptions.RemoveEmptyEntries)
            Dim t = raw.Trim()
            If t.StartsWith("{", StringComparison.Ordinal) AndAlso t.Contains("""schema""") Then
                line = t
                Exit For
            End If
        Next
        If line Is Nothing Then
            problem = "vd_mgr_stale_failed"
            Return Nothing
        End If

        Try
            Using doc = JsonDocument.Parse(line)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object OrElse Str(root, "schema") <> Schema Then
                    problem = "vd_mgr_stale_format"
                    Return Nothing
                End If
                Dim ver = CInt(Num(root, "version"))
                If ver < 1 OrElse ver > KnownVersion Then
                    problem = "vd_mgr_stale_format"
                    Return Nothing
                End If
                Dim s As New DiskSnapshot With {
                    .Version = ver,
                    .At = Stamp(root, "at"),
                    .Packaged = Bool(root, "packaged")
                }
                Dim tr As JsonElement
                If root.TryGetProperty("transport", tr) AndAlso tr.ValueKind = JsonValueKind.Object Then
                    s.TransportReady = Bool(tr, "ready")
                    s.InitiatorService = Str(tr, "initiator_service")
                    s.TransportReason = Str(tr, "reason")
                End If
                s.Guard = GuardOf(root)
                Dim fms As JsonElement
                If root.TryGetProperty("fms", fms) AndAlso fms.ValueKind = JsonValueKind.Object Then
                    s.FMSAvailability = Str(fms, "availability")
                    s.FMSMode = Str(fms, "mode")
                End If
                Dim disksEl As JsonElement
                If Not root.TryGetProperty("disks", disksEl) OrElse disksEl.ValueKind <> JsonValueKind.Array Then
                    problem = "vd_mgr_stale_format"
                    Return Nothing
                End If
                For Each item In disksEl.EnumerateArray()
                    If item.ValueKind = JsonValueKind.Object Then s.Disks.Add(RecordOf(item))
                Next
                Return s
            End Using
        Catch ex As Exception
            ShellLog.Write("read the disk snapshot", ex)
            problem = "vd_mgr_stale_format"
            Return Nothing
        End Try
    End Function

    Private Shared Function GuardOf(root As JsonElement) As DiskGuardState
        Dim g As JsonElement
        If Not root.TryGetProperty("guard", g) OrElse g.ValueKind <> JsonValueKind.Object Then Return Nothing
        Dim out As New DiskGuardState With {
            .Installed = Bool(g, "installed"),
            .Running = Bool(g, "running"),
            .LastRun = Stamp(g, "last_run"),
            .Ended = Str(g, "ended")
        }
        Dim rowsEl As JsonElement
        If g.TryGetProperty("containers", rowsEl) AndAlso rowsEl.ValueKind = JsonValueKind.Array Then
            For Each r In rowsEl.EnumerateArray()
                If r.ValueKind <> JsonValueKind.Object Then Continue For
                out.Containers.Add(New DiskGuardRunRow With {
                    .Name = Str(r, "name"),
                    .Path = Str(r, "path"),
                    .Action = Str(r, "action"),
                    .Outcome = Str(r, "outcome"),
                    .Reason = Str(r, "reason"),
                    .BytesSaved = CLng(Num(r, "bytes_saved"))
                })
            Next
        End If
        Return out
    End Function

    Private Shared Function RecordOf(d As JsonElement) As DiskRecord
        Dim r As New DiskRecord With {
            .Kind = If(Str(d, "kind") = "image", "image", "container"),
            .Name = Str(d, "name"),
            .Path = Str(d, "path"),
            .ContainerId = Str(d, "container_id"),
            .Registered = Bool(d, "registered"),
            .FileState = If(Str(d, "file") = "", "ok", Str(d, "file")),
            .FileError = Str(d, "file_error"),
            .Profile = Str(d, "profile"),
            .LogicalSize = CLng(Num(d, "logical_size")),
            .LastGoodSave = Stamp(d, "last_good_save"),
            .AutoMount = Bool(d, "auto"),
            .[Shared] = Bool(d, "shared"),
            .ShareReadOnly = Bool(d, "share_read_only"),
            .RootName = Str(d, "root_name"),
            .Holder = HolderOf(Str(d, "holder"), Bool(d, "shared")),
            .SharedState = Str(d, "shared_state"),
            .Autostart = Bool(d, "autostart"),
            .HasStoredKey = Bool(d, "has_stored_key"),
            .OpenHandles = CInt(Num(d, "open_handles")),
            .Carrier = If(Str(d, "carrier") = "partition", "partition", "file"),
            .Locator = Str(d, "locator")
        }
        Select Case Str(d, "protection")
            Case "obfuscated" : r.Protection = DiskProtection.Obfuscated
            Case "encrypted" : r.Protection = DiskProtection.Encrypted
        End Select
        r.SaveInProgress = Bool(d, "save_in_progress")
        Dim cleanEl As JsonElement
        If d.TryGetProperty("clean", cleanEl) AndAlso (cleanEl.ValueKind = JsonValueKind.True OrElse cleanEl.ValueKind = JsonValueKind.False) Then
            r.Clean = cleanEl.GetBoolean()
        End If
        Dim recEl As JsonElement
        If d.TryGetProperty("recovery", recEl) AndAlso recEl.ValueKind = JsonValueKind.Object Then
            r.Recovery = New DiskRecoveryState With {
                .Kind = Str(recEl, "kind"),
                .State = Str(recEl, "state"),
                .Check = Str(recEl, "check"),
                .At = Stamp(recEl, "at"),
                .Attempts = CInt(Num(recEl, "attempts")),
                .Reason = Str(recEl, "reason"),
                .ReportTail = Str(recEl, "report_tail")
            }
        End If
        If r.IsImage Then
            r.Letter = LetterOf(Str(d, "letter"))
            r.MountedAt = Stamp(d, "mounted_at")
            r.ServerAlive = True
            Return r
        End If
        Dim m As JsonElement
        If d.TryGetProperty("mount", m) AndAlso m.ValueKind = JsonValueKind.Object Then
            r.Letter = LetterOf(Str(m, "letter"))
            r.ReadOnly = Bool(m, "read_only")
            r.MountedAt = Stamp(m, "mounted_at")
            r.ServerAlive = Bool(m, "server_alive")
            Dim ram As JsonElement
            If m.TryGetProperty("ram", ram) AndAlso ram.ValueKind = JsonValueKind.Object Then
                r.HasRam = True
                r.RamDirty = CLng(Num(ram, "dirty_bytes"))
                r.RamSaving = Bool(ram, "saving")
                r.RamLastGoodSave = Stamp(ram, "last_good_save")
                r.RamSaveError = Str(ram, "save_error").Trim()
            End If
        End If
        Return r
    End Function

    Public Shared Function HolderOf(raw As String, isShared As Boolean) As String
        Select Case raw
            Case "none", "file-do", "fms-service", "fms-session", "unknown" : Return raw
            Case "" : Return If(isShared, "unknown", "none")
        End Select
        Return "unknown"
    End Function

    Private Shared Function Str(d As JsonElement, key As String) As String
        Dim el As JsonElement
        If d.TryGetProperty(key, el) AndAlso el.ValueKind = JsonValueKind.String Then Return If(el.GetString(), "")
        Return ""
    End Function

    Private Shared Function Bool(d As JsonElement, key As String) As Boolean
        Dim el As JsonElement
        If d.TryGetProperty(key, el) AndAlso (el.ValueKind = JsonValueKind.True OrElse el.ValueKind = JsonValueKind.False) Then
            Return el.GetBoolean()
        End If
        Return False
    End Function

    Private Shared Function Num(d As JsonElement, key As String) As Decimal
        Dim el As JsonElement
        If d.TryGetProperty(key, el) AndAlso el.ValueKind = JsonValueKind.Number Then
            Dim dec As Decimal
            If el.TryGetDecimal(dec) Then Return dec
        End If
        Return 0D
    End Function

    Private Shared Function Stamp(d As JsonElement, key As String) As DateTimeOffset?
        Dim s = Str(d, key)
        If s = "" Then Return Nothing
        Dim t As DateTimeOffset
        If DateTimeOffset.TryParse(s, CultureInfo.InvariantCulture, DateTimeStyles.None, t) Then Return t
        Return Nothing
    End Function

    Private Shared Function LetterOf(s As String) As String
        Dim t = If(s, "").Trim().TrimEnd("\"c)
        Return If(TargetPath.IsDriveToken(t), t.ToUpperInvariant(), "")
    End Function
End Class

Public Module DiskStateProbe

    Friend Const TimeoutMs As Integer = 8000
    Friend Enabled As Boolean = True
    Friend ReadOnly Arguments As String() = {"--no-history", "vd", "status", "json"}

    Public Function Read(ByRef problem As String) As DiskSnapshot
        problem = ""
        If Not Enabled Then
            problem = "vd_mgr_stale_failed"
            Return Nothing
        End If
        Try
            Dim psi = CliRunner.NewStartInfo(CliRunner.LocateCLI(), ArgQuoting.JoinArgs(Arguments), CliRunner.GetAppDataDir(), False)
            Dim sb As New StringBuilder()
            Dim gate As New Object()
            Using p As New Process With {.StartInfo = psi}
                AddHandler p.OutputDataReceived, Sub(s, e)
                                                     If e.Data Is Nothing Then Return
                                                     SyncLock gate
                                                         sb.AppendLine(e.Data)
                                                     End SyncLock
                                                 End Sub
                AddHandler p.ErrorDataReceived, Sub(s, e)
                                                End Sub
                p.Start()
                ChildJob.Assign(p)
                p.BeginOutputReadLine()
                p.BeginErrorReadLine()
                Try
                    p.StandardInput.Close()
                Catch
                End Try
                If Not p.WaitForExit(TimeoutMs) Then
                    Try
                        p.Kill()
                    Catch
                    End Try
                    problem = "vd_mgr_stale_timeout"
                    Return Nothing
                End If
                p.WaitForExit()
                Dim text As String
                SyncLock gate
                    text = sb.ToString()
                End SyncLock
                If p.ExitCode <> 0 Then
                    problem = If((p.ExitCode = 2 OrElse p.ExitCode = 10) AndAlso Not text.Contains("""schema"""), "vd_mgr_stale_old_cli", "vd_mgr_stale_failed")
                    ShellLog.Info("vd status json ended with " & p.ExitCode.ToString(CultureInfo.InvariantCulture))
                    Return Nothing
                End If
                Return DiskSnapshot.Parse(text, problem)
            End Using
        Catch ex As Exception
            ShellLog.Write("read the disk state", ex)
            problem = "vd_mgr_stale_failed"
            Return Nothing
        End Try
    End Function

End Module

Public Module DiskCommands

    Public Const CredentialEnvName As String = "FILEDO_SHELL_CRED"
    Public Const NewCredentialEnvName As String = "FILEDO_SHELL_CRED_NEW"
    Public Const OfflineWriterRefusal As String = "was not closed cleanly and needs an answer"
    Public Const GroupKey As String = "rail_group_disks"

    Public ReadOnly VdNamespaceWords As String() = {"vd", "vdisk"}
    Public ReadOnly VdFormatWords As String() = {"format"}
    Public ReadOnly VdDestroyWords As String() = {"destroy", "erase"}
    Public ReadOnly VdUnmountWords As String() = {"unmount", "umount", "detach"}

    Private ReadOnly SizePattern As New Regex("^\d+(\.\d+)?\s*([kmgt]i?b?)?$", RegexOptions.IgnoreCase Or RegexOptions.CultureInvariant)
    Private ReadOnly MountedLine As New Regex("^Mounted\b.*?\bat ([A-Za-z]:)", RegexOptions.CultureInvariant Or RegexOptions.Multiline)

    Public Function IsSize(text As String) As Boolean
        If String.IsNullOrWhiteSpace(text) Then Return False
        Return SizePattern.IsMatch(text.Trim())
    End Function

    Public Function IsOneOfWords(token As String, words As String()) As Boolean
        If String.IsNullOrEmpty(token) OrElse words Is Nothing Then Return False
        For Each w In words
            If String.Equals(token, w, StringComparison.OrdinalIgnoreCase) Then Return True
        Next
        Return False
    End Function

    Public Function MountedLetterIn(output As String) As String
        If String.IsNullOrEmpty(output) Then Return ""
        Dim m = MountedLine.Match(output)
        Return If(m.Success, m.Groups(1).Value.ToUpperInvariant(), "")
    End Function

    Public Function ActsOnContainer(verb As String) As Boolean
        Select Case verb
            Case "new", "list" : Return False
        End Select
        Return True
    End Function

    Public Function RefusedWhileMounted(verb As String) As Boolean
        Select Case verb
            Case "format", "chkdsk", "destroy", "compact", "grow", "pass"
                Return True
        End Select
        Return False
    End Function

    Public Function TakesCredential(verb As String) As Boolean
        Select Case verb
            Case "new", "mount", "verify", "export", "compact", "grow", "format", "chkdsk", "seal", "clone", "pass"
                Return True
        End Select
        Return False
    End Function

    Public Function NeedsTransport(verb As String) As Boolean
        Select Case verb
            Case "mount", "unmount", "save", "format", "chkdsk", "auto", "guard"
                Return True
        End Select
        Return False
    End Function

    Public Function Build(verb As String, target As String, o As DiskOptions) As List(Of String)
        Dim a As New List(Of String)()
        Dim hasTarget = Not String.IsNullOrEmpty(target)
        If o Is Nothing Then o = New DiskOptions()

        Select Case verb
            Case "share", "open", "close", "autostart"
                a.AddRange(New String() {"vd", verb})
                If hasTarget Then a.Add(target)
                If verb = "share" Then
                    a.Add(If(o.ShareOn, "on", "off"))
                    If o.ShareOn Then
                        If o.ReadOnly Then a.Add("ro")
                        If o.Name.Trim() <> "" Then a.AddRange(New String() {"as", o.Name.Trim()})
                    End If
                ElseIf verb = "autostart" Then
                    a.Add(If(o.ShareOn, "on", "off"))
                    If o.ShareOn Then a.Add("consent")
                End If
                If o.HasCredential AndAlso (verb = "open" OrElse (verb = "autostart" AndAlso o.ShareOn)) Then
                    a.Add("pe:" & CredentialEnvName)
                End If
                Return a
            Case "list"
                a.AddRange(New String() {"vd", "status", "json"})
                Return a
            Case "new"
                a.AddRange(New String() {"vd", "new"})
                If hasTarget Then a.Add(target)
                If o.Size.Trim() <> "" Then a.Add(o.Size.Trim())
                a.Add(o.Profile)
                If o.Label.Trim() <> "" Then
                    a.Add("label")
                    a.Add(o.Label.Trim())
                End If
                If o.HasCredential Then a.Add("pe:" & CredentialEnvName)
                Return a
            Case "auto"
                a.AddRange(New String() {"vd", "auto"})
                If o.AutoOn Then
                    If hasTarget Then a.Add(target)
                    a.Add("logon")
                Else
                    a.Add("off")
                    If hasTarget Then a.Add(target)
                End If
                Return a
            Case "guard"
                a.AddRange(New String() {"vd", "guard", If(o.GuardOn, "on", "off")})
                Return a
            Case "add"
                a.Add("vd")
                If o.Remember Then
                    a.Add("add")
                    If hasTarget Then a.Add(target)
                    If o.Name.Trim() <> "" Then
                        a.Add("as")
                        a.Add(o.Name.Trim())
                    End If
                Else
                    a.Add("forget")
                    If hasTarget Then a.Add(target)
                End If
                Return a
        End Select

        If hasTarget Then a.Add(target)
        a.Add(verb)
        Select Case verb
            Case "mount"
                If o.ReadOnly Then a.Add("ro")
                If o.Letter <> "" Then
                    a.Add("as")
                    a.Add(o.Letter)
                End If
            Case "unmount"
                If o.Force OrElse o.NoSave Then a.Add("force")
                If o.NoSave Then a.Add("nosave")
            Case "export"
                If o.Dest.Trim() <> "" Then a.Add(o.Dest.Trim())
                a.Add(If(o.ExportForm = "vhd", "vhd", "raw"))
            Case "grow"
                If o.Size.Trim() <> "" Then a.Add(o.Size.Trim())
            Case "format"
                a.Add("fs")
                a.Add(If(o.FileSystem = "exfat", "exfat", "ntfs"))
                If o.Label.Trim() <> "" Then
                    a.Add("label")
                    a.Add(o.Label.Trim())
                End If
                a.Add("force")
            Case "chkdsk"
                If o.Repair Then
                    a.Add("fix")
                    a.Add("force")
                End If
            Case "seal", "clone"
                If o.Dest.Trim() <> "" Then a.Add(o.Dest.Trim())
                If o.NoPass Then a.Add("nopass")
            Case "destroy"
                If o.Wipe Then a.Add("wipe")
                a.Add("force")
            Case "pass"
                If o.HasCredential Then a.Add("pe:" & CredentialEnvName)
                a.Add("new")
                a.Add("pe:" & NewCredentialEnvName)
                Return a
        End Select

        If TakesCredential(verb) AndAlso o.Protection <> DiskProtection.Obfuscated AndAlso o.HasCredential Then
            a.Add("pe:" & CredentialEnvName)
        End If
        Return a
    End Function

    Public Function IsFddPath(path As String) As Boolean
        Return Not String.IsNullOrEmpty(path) AndAlso path.Trim().EndsWith(".fdd", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Function FileFilter(name As String, pattern As String, allName As String) As String
        Return name & "|" & pattern & "|" & allName & "|*.*"
    End Function

    Public Function ExitKey(code As Integer) As String
        Select Case code
            Case 10 : Return "vd_exit_2"
            Case 20 : Return "vd_exit_3"
            Case 21 : Return "vd_exit_4"
            Case 11, 12, 13, 14, 15 : Return "vd_exit_5"
            Case 22 : Return "vd_exit_6"
            Case 23 : Return "vd_exit_7"
            Case 24 : Return "vd_exit_8"
        End Select
        Return ""
    End Function

    Public Function ExitKeyFor(verb As String, code As Integer, output As String) As String
        If code = 10 AndAlso (verb = "grow" OrElse verb = "compact") AndAlso
           If(output, "").IndexOf(OfflineWriterRefusal, StringComparison.Ordinal) >= 0 Then Return "vd_exit_2_writer"
        If code = 21 AndAlso verb = "chkdsk" Then Return "vd_exit_4_chkdsk"
        Return ExitKey(code)
    End Function

End Module

Public Enum DiskRowState
    Busy
    ServerGone
    Unsaved
    Mounted
    Image
    Missing
    Different
    Unreadable
    Unclean
    NotMounted
End Enum

Public Enum DiskAction
    Mount
    MountReadOnly
    MountAs
    Unmount
    UnmountImage
    OpenDrive
    SaveNow
    Info
    Verify
    AutoOn
    AutoOff
    Autostart
    AddToList
    Forget
    ShowInFolder
    CopyPath
    NewDisk
    MountImage
    Export
    Compact
    Grow
    Seal
    Clone
    ChangePassword
    Format
    Destroy
    Refresh
    ImageToFile
    Adopt
    ShareDisk
    OpenShared
    CloseShared
    UnshareDisk
    ShareAutoOn
    ShareAutoOff
    CheckVolume
    RepairVolume
End Enum

Public Enum DiskActionKind
    Quick
    Local
    Delegated
    Destructive
End Enum

Public NotInheritable Class DiskContext
    Public Property Packaged As Boolean = False
    Public Property TransportReady As Boolean = True
    Public Property TransportReason As String = ""
    Public Property FMSAvailability As String = "unknown"
End Class

Public Module DiskGlyphs

    Public Const CreateDisk As String = "action.create-disk"
    Public Const MountDisk As String = "action.mount-disk"
    Public Const UnmountDisk As String = "action.unmount-disk"
    Public Const CompactDisk As String = "action.compact"
    Public Const GrowDisk As String = "action.grow"
    Public Const FormatDisk As String = "action.format"
    Public Const SealDisk As String = "action.seal"
    Public Const ChangePassword As String = "action.change-password"
    Public Const AutoMount As String = "action.auto-mount"
    Public Const RememberName As String = "action.remember-name"
    Public Const Autostart As String = "action.autostart"
    Public Const DiskContainer As String = "content.disk-container"
    Public Const Help As String = "app.help"
    Public Const Tour As String = "app.tour"
    Public Const More As String = "nav.more"
    Public Const CloseIt As String = "nav.close"
    Public Const ClearInput As String = "action.clear-input"
    Public Const OpenExternal As String = "nav.open-external"
    Public Const ShowDetails As String = "nav.expand"
    Public Const HideDetails As String = "nav.collapse"
    Public Const TableColumns As String = "view.table"
    Public Const StopRun As String = "action.cancel"
    Public Const ClearQueue As String = "action.clear-all"

    Public Function [For](a As DiskAction) As String
        Select Case a
            Case DiskAction.ShareDisk : Return "action.share"
            Case DiskAction.OpenShared : Return MountDisk
            Case DiskAction.CloseShared : Return UnmountDisk
            Case DiskAction.UnshareDisk : Return "action.remove"
            Case DiskAction.ShareAutoOn, DiskAction.ShareAutoOff : Return Autostart
            Case DiskAction.NewDisk : Return CreateDisk
            Case DiskAction.AddToList : Return RememberName
            Case DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.MountAs, DiskAction.MountImage : Return MountDisk
            Case DiskAction.Unmount, DiskAction.UnmountImage : Return UnmountDisk
            Case DiskAction.OpenDrive : Return OpenExternal
            Case DiskAction.SaveNow : Return "action.save"
            Case DiskAction.Info : Return "app.info"
            Case DiskAction.Verify, DiskAction.CheckVolume : Return "action.verify"
            Case DiskAction.RepairVolume : Return "action.recover-drive"
            Case DiskAction.AutoOn, DiskAction.AutoOff : Return AutoMount
            Case DiskAction.Autostart : Return Autostart
            Case DiskAction.Forget : Return "action.remove"
            Case DiskAction.ShowInFolder : Return "content.folder"
            Case DiskAction.CopyPath, DiskAction.Clone : Return "action.copy"
            Case DiskAction.Export : Return "action.export"
            Case DiskAction.ImageToFile : Return "action.image-to-file"
            Case DiskAction.Adopt : Return RememberName
            Case DiskAction.Compact : Return CompactDisk
            Case DiskAction.Grow : Return GrowDisk
            Case DiskAction.Seal : Return SealDisk
            Case DiskAction.ChangePassword : Return ChangePassword
            Case DiskAction.Format : Return FormatDisk
            Case DiskAction.Destroy : Return "action.delete"
            Case DiskAction.Refresh : Return "action.refresh"
        End Select
        Return ""
    End Function

End Module

Public Module DiskStates

    Public NotInheritable Class FmsText
        Public Main As String = ""
        Public Tail As String = ""
    End Class

    Public Function StateOf(r As DiskRecord, busyVerb As String) As DiskRowState
        If Not String.IsNullOrEmpty(busyVerb) Then Return DiskRowState.Busy
        If r.IsImage Then Return DiskRowState.Image
        If r.IsMounted Then
            If Not r.ServerAlive Then Return DiskRowState.ServerGone
            If r.HasRam AndAlso (r.RamDirty > 0 OrElse r.RamSaveError <> "") Then Return DiskRowState.Unsaved
            Return DiskRowState.Mounted
        End If
        Select Case r.FileState
            Case "missing" : Return DiskRowState.Missing
            Case "different" : Return DiskRowState.Different
            Case "unreadable" : Return DiskRowState.Unreadable
        End Select
        If r.Clean.HasValue AndAlso Not r.Clean.Value AndAlso Not HeldForWriting(r) Then Return DiskRowState.Unclean
        Return DiskRowState.NotMounted
    End Function

    ''' <summary>A disk the FMS worker holds open for writing has its clean marker down because it is in use
    ''' (FDD-BEHAVIOUR section 5), not because it was not closed cleanly. A read-only share writes nothing,
    ''' so there the marker still speaks about an earlier session.</summary>
    Private Function HeldForWriting(r As DiskRecord) As Boolean
        Return r.IsShared AndAlso Not r.ShareReadOnly AndAlso
               (r.SharedState = "open" OrElse r.SharedState = "opening" OrElse r.SharedState = "closing")
    End Function

    Public Function StateText(r As DiskRecord, state As DiskRowState, busyVerb As String, dict As Dictionary(Of String, String)) As String
        Dim text = BaseStateText(r, state, busyVerb, dict)
        Dim fms = FmsStateText(r, state, dict)
        If fms.Main <> "" Then Return fms.Main
        If fms.Tail <> "" Then Return text & " - " & fms.Tail
        Return text
    End Function

    Public Function FmsStateText(r As DiskRecord, state As DiskRowState, dict As Dictionary(Of String, String)) As FmsText
        Dim none As New FmsText()
        If Not r.IsShared Then Return none
        Select Case state
            Case DiskRowState.Mounted, DiskRowState.Unsaved, DiskRowState.NotMounted, DiskRowState.Unclean
            Case Else
                Return none
        End Select
        Dim s = If(New String() {"open", "closed", "opening", "closing", "locked", "failed"}.Contains(r.SharedState), r.SharedState, "unknown")
        Dim word = T(dict, "vd_mgr_state_fms_" & s)
        If s = "open" AndAlso state = DiskRowState.NotMounted Then Return New FmsText With {.Main = T(dict, "vd_mgr_state_fms_open_main")}
        Return New FmsText With {.Tail = word}
    End Function

    Private Function BaseStateText(r As DiskRecord, state As DiskRowState, busyVerb As String, dict As Dictionary(Of String, String)) As String
        Dim rec = If(r IsNot Nothing, r.Recovery, Nothing)
        Select Case state
            Case DiskRowState.Busy : Return T(dict, BusyKey(busyVerb))
            Case DiskRowState.ServerGone
                If rec IsNot Nothing AndAlso rec.State = "retrying" AndAlso (rec.Kind = "remount" OrElse rec.Kind = "unclean_ro") Then
                    Return Localization.Format(T(dict, "vd_mgr_state_server_gone_retrying_fmt"), Math.Max(1, rec.Attempts))
                End If
                If rec IsNot Nothing AndAlso rec.State = "failed" Then
                    Return T(dict, "vd_mgr_state_server_gone_failed")
                End If
                Return T(dict, "vd_mgr_state_server_gone_row")
            Case DiskRowState.Unsaved
                Return Localization.Format(T(dict, If(r.RamSaveError <> "", "vd_mgr_state_save_failing_row_fmt", "vd_mgr_state_unsaved_row_fmt")), SizeText(r.RamDirty))
            Case DiskRowState.Mounted
                If VdAutoRepair.Failed(r) Then Return T(dict, "vd_mgr_state_auto_failed")
                If rec IsNot Nothing AndAlso rec.Kind = VdAutoRepair.RecoveryKind AndAlso rec.State = "recovered" Then
                    Return T(dict, If(rec.Check = "problems", "vd_mgr_state_auto_repaired_mounted", "vd_mgr_state_auto_clean_mounted"))
                End If
                If r.ReadOnly AndAlso r.Clean.HasValue AndAlso Not r.Clean.Value Then
                    If rec IsNot Nothing AndAlso rec.Kind = "unclean_ro" AndAlso rec.State = "mounted_ro" Then
                        If rec.Check = "clean" Then Return T(dict, "vd_mgr_state_unclean_ro_clean")
                        If rec.Check = "problems" Then Return T(dict, "vd_mgr_state_unclean_ro_problems")
                    End If
                    Return T(dict, "vd_mgr_state_unclean_ro")
                End If
                If rec IsNot Nothing AndAlso rec.Kind = "remount" AndAlso rec.State = "recovered" Then
                    Return T(dict, "vd_mgr_state_mounted_recovered")
                End If
                If rec IsNot Nothing AndAlso rec.Kind = "reconnect" AndAlso rec.State = "recovered" Then
                    Return T(dict, "vd_part_state_mounted_reconnected")
                End If
                Return T(dict, If(r.ReadOnly, "vd_mgr_state_mounted_ro", "vd_mgr_state_mounted"))
            Case DiskRowState.Image : Return T(dict, "vd_mgr_state_image")
            Case DiskRowState.Missing
                If r.IsPartition Then
                    If rec IsNot Nothing AndAlso rec.Kind = "reconnect" AndAlso rec.State = "retrying" Then
                        Return T(dict, "vd_part_state_missing_waiting")
                    End If
                    Return T(dict, "vd_part_state_missing_row")
                End If
                Return T(dict, "vd_mgr_state_missing_row")
            Case DiskRowState.Different : Return T(dict, If(r.IsPartition, "vd_part_state_different_row", "vd_mgr_state_different_row"))
            Case DiskRowState.Unreadable : Return T(dict, "vd_mgr_state_unreadable_row")
            Case DiskRowState.Unclean
                If VdAutoRepair.Failed(r) Then Return T(dict, "vd_mgr_state_auto_failed")
                If rec IsNot Nothing AndAlso rec.Kind = "unclean_ro" AndAlso rec.State = "retrying" Then
                    Return T(dict, "vd_mgr_state_unclean_checking")
                End If
                If rec IsNot Nothing AndAlso rec.Kind = "unclean_ro" AndAlso rec.State = "failed" Then
                    Return T(dict, "vd_mgr_state_unclean_failed")
                End If
                If String.Equals(r.Profile, "sealed", StringComparison.OrdinalIgnoreCase) Then
                    Return T(dict, "vd_mgr_state_unclean_sealed_row")
                End If
                Return T(dict, "vd_mgr_state_unclean_row")
        End Select
        If r IsNot Nothing AndAlso r.IsPartition AndAlso
           (r.ReconnectedAt.HasValue OrElse (rec IsNot Nothing AndAlso rec.Kind = "reconnect" AndAlso rec.State = "recovered")) Then
            Return T(dict, "vd_part_state_reconnected")
        End If
        Return T(dict, "vd_mgr_state_not_mounted")
    End Function

    Public Function HolderKey(token As String) As String
        Select Case token
            Case "none" : Return "vd_mgr_holder_none"
            Case "file-do" : Return "vd_mgr_holder_filedo"
            Case "fms-service" : Return "vd_mgr_holder_fms_service"
            Case "fms-session" : Return "vd_mgr_holder_fms_session"
        End Select
        Return "vd_mgr_holder_unknown"
    End Function

    Public Function SharedSentences(r As DiskRecord, dict As Dictionary(Of String, String)) As List(Of String)
        Dim out As New List(Of String)()
        If Not r.IsShared Then Return out
        Dim holder = T(dict, HolderKey(r.Holder))
        Dim info = If(r.RootName = "",
                      Localization.Format(T(dict, "vd_mgr_detail_shared_noroot_fmt"), holder),
                      Localization.Format(T(dict, "vd_mgr_detail_shared_fmt"), r.RootName, holder))
        If r.OpenHandles > 0 Then info &= " " & Localization.Format(T(dict, "vd_mgr_detail_open_handles_fmt"), r.OpenHandles)
        out.Add(info)
        out.Add(T(dict, If(r.ShareReadOnly, "vd_share_access_ro", "vd_share_access_rw")))
        out.Add(T(dict, "vd_share_state_" & If(New String() {"open", "closed", "opening", "closing", "locked", "failed"}.Contains(r.SharedState), r.SharedState, "unknown")))
        If r.Autostart Then out.Add(T(dict, If(r.HasStoredKey, "vd_mgr_detail_autostart_key_on", "vd_mgr_detail_autostart_on")))
        Return out
    End Function

    Public Function ChkdskDoneKey(a As DiskAction, exitCode As Integer) As String
        Select Case a
            Case DiskAction.CheckVolume
                If exitCode = 0 OrElse exitCode = 2 Then Return "vd_mgr_done_chkdsk_clean_fmt"
            Case DiskAction.RepairVolume
                If exitCode = 0 OrElse exitCode = 2 Then Return "vd_mgr_done_repair_clean_fmt"
                If exitCode = 1 Then Return "vd_mgr_done_repair_fixed_fmt"
        End Select
        Return ""
    End Function

    Public Function BusyKey(verb As String) As String
        Select Case verb
            Case "mount" : Return "vd_mgr_state_busy_mount"
            Case "unmount" : Return "vd_mgr_state_busy_unmount"
            Case "verify" : Return "vd_mgr_state_busy_verify"
            Case "chkdsk" : Return "vd_mgr_state_busy_chkdsk"
            Case "save" : Return "vd_mgr_state_busy_save"
            Case "queued" : Return "vd_mgr_state_queued"
        End Select
        Return "vd_mgr_state_busy_other"
    End Function

    Public Function NeedsRepair(r As DiskRecord, state As DiskRowState) As Boolean
        If r Is Nothing OrElse r.IsImage OrElse r.IsPartition Then Return False
        If String.Equals(r.Profile, "sealed", StringComparison.OrdinalIgnoreCase) Then Return False
        If state = DiskRowState.Unclean Then Return True
        Return r.IsMounted AndAlso r.ReadOnly AndAlso r.ServerAlive AndAlso r.Clean.HasValue AndAlso Not r.Clean.Value
    End Function

    Public Function GlyphOf(state As DiskRowState) As String
        Select Case state
            Case DiskRowState.Mounted, DiskRowState.Image : Return "status.ok"
            Case DiskRowState.Unsaved, DiskRowState.Missing, DiskRowState.Different, DiskRowState.Unclean : Return "status.warning"
            Case DiskRowState.ServerGone, DiskRowState.Unreadable : Return "status.error"
        End Select
        Return Nothing
    End Function

    Public Function GlyphOf(r As DiskRecord, state As DiskRowState) As String
        If NeedsRepair(r, state) Then Return "status.warning"
        Return GlyphOf(state)
    End Function

    Public Function ToneOf(state As DiskRowState) As Tone
        Select Case state
            Case DiskRowState.Mounted, DiskRowState.Image : Return Tone.Ok
            Case DiskRowState.Unsaved, DiskRowState.Missing, DiskRowState.Different, DiskRowState.Unclean : Return Tone.Warning
            Case DiskRowState.ServerGone, DiskRowState.Unreadable : Return Tone.Danger
        End Select
        Return Tone.Neutral
    End Function

    Public Function ToneOf(r As DiskRecord, state As DiskRowState) As Tone
        If NeedsRepair(r, state) Then Return Tone.Warning
        Return ToneOf(state)
    End Function

    Public Function RecoveryDetailSentences(r As DiskRecord, dict As Dictionary(Of String, String), whenFn As Func(Of DateTimeOffset?, String)) As List(Of String)
        Dim out As New List(Of String)()
        If r Is Nothing Then Return out
        Dim fmtWhen = Function(at As DateTimeOffset?) As String
                          If whenFn IsNot Nothing Then Return whenFn(at)
                          If Not at.HasValue Then Return T(dict, "vd_mgr_detail_never")
                          Return at.Value.LocalDateTime.ToString("g", CultureInfo.CurrentCulture)
                      End Function
        If r.ReconnectedAt.HasValue Then
            out.Add(Localization.Format(T(dict, "vd_mgr_detail_part_reconnected_fmt"), fmtWhen(r.ReconnectedAt)))
        End If
        Dim rec = r.Recovery
        If rec Is Nothing OrElse rec.Kind = "" OrElse rec.State = "" Then Return out
        Dim ts = fmtWhen(rec.At)
        Select Case rec.Kind
            Case VdAutoRepair.RecoveryKind
                Dim key = ""
                If rec.State = "failed" Then
                    key = "vd_mgr_detail_rec_auto_failed_fmt"
                ElseIf rec.State = "recovered" Then
                    key = If(rec.Check = "problems", "vd_mgr_detail_rec_auto_repaired_fmt", "vd_mgr_detail_rec_auto_clean_fmt")
                End If
                If key <> "" Then
                    out.Add(Localization.Format(T(dict, key), ts))
                    If rec.Reason <> "" Then out.Add(rec.Reason)
                    If rec.ReportTail <> "" Then out.Add(rec.ReportTail)
                End If
            Case "unclean_ro"
                Select Case rec.State
                    Case "mounted_ro"
                        Select Case rec.Check
                            Case "clean"
                                out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_unclean_ro_clean_fmt"), ts))
                            Case "problems"
                                out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_unclean_ro_problems_fmt"), ts))
                            Case Else
                                out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_unclean_ro_other_fmt"), ts))
                        End Select
                    Case "retrying"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_unclean_retrying_fmt"), Math.Max(1, rec.Attempts)))
                    Case "failed"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_unclean_failed_fmt"), ts, rec.Reason))
                End Select
            Case "remount"
                Select Case rec.State
                    Case "retrying"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_remount_retrying_fmt"), Math.Max(1, rec.Attempts), rec.Reason))
                    Case "recovered"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_remount_recovered_fmt"), ts))
                    Case "failed"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_remount_failed_fmt"), ts, rec.Reason))
                End Select
            Case "reconnect"
                Select Case rec.State
                    Case "retrying"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_reconnect_retrying_fmt"), Math.Max(1, rec.Attempts), rec.Reason))
                    Case "recovered"
                        out.Add(Localization.Format(T(dict, "vd_mgr_detail_rec_reconnect_recovered_fmt"), ts))
                End Select
        End Select
        Return out
    End Function

    Public Function VerifyGuidance(r As DiskRecord, state As DiskRowState, verifyOutcome As String, dict As Dictionary(Of String, String)) As List(Of String)
        Dim out As New List(Of String)()
        If r Is Nothing OrElse r.IsImage Then Return out
        Dim checkedKey As String
        Dim nextKey As String
        Select Case state
            Case DiskRowState.Missing, DiskRowState.Unreadable, DiskRowState.Different
                checkedKey = "vd_mgr_guide_inaccessible_checked"
                nextKey = "vd_mgr_guide_inaccessible_next"
            Case DiskRowState.Unclean, DiskRowState.ServerGone
                checkedKey = "vd_mgr_guide_unclean_checked"
                nextKey = "vd_mgr_guide_unclean_next"
            Case DiskRowState.Busy
                checkedKey = "vd_mgr_guide_busy_checked"
                nextKey = "vd_mgr_guide_busy_next"
            Case Else
                Select Case If(verifyOutcome, "")
                    Case "passed"
                        checkedKey = "vd_mgr_guide_clean_verified_checked"
                    Case "failed"
                        checkedKey = "vd_mgr_guide_verify_failed_checked"
                    Case "stopped"
                        checkedKey = "vd_mgr_guide_verify_stopped_checked"
                    Case Else
                        checkedKey = "vd_mgr_guide_clean_checked"
                End Select
                If String.Equals(verifyOutcome, "failed", StringComparison.Ordinal) Then
                    nextKey = "vd_mgr_guide_verify_failed_next"
                ElseIf state = DiskRowState.Unsaved Then
                    nextKey = "vd_mgr_guide_unsaved_next"
                Else
                    nextKey = "vd_mgr_guide_clean_next"
                End If
        End Select
        out.Add(T(dict, checkedKey))
        out.Add(T(dict, nextKey))
        Return out
    End Function

    Public Function ProtectionText(r As DiskRecord, dict As Dictionary(Of String, String)) As String
        If r.IsImage Then Return "-"
        Select Case r.Protection
            Case DiskProtection.Obfuscated : Return T(dict, "vd_mgr_prot_obfuscated")
            Case DiskProtection.Encrypted : Return T(dict, "vd_mgr_prot_encrypted")
        End Select
        Return "-"
    End Function

    Public Function ProfileText(r As DiskRecord) As String
        If r.IsImage Then Return r.ImageFormat
        Return r.Profile
    End Function

    Public Function SizeText(n As Long) As String
        If n <= 0 Then Return "0 MiB"
        Const GiB As Long = 1L << 30
        Const TiB As Long = 1L << 40
        If n >= TiB AndAlso n Mod TiB = 0 Then Return (n \ TiB).ToString(CultureInfo.InvariantCulture) & " TiB"
        If n >= GiB AndAlso n Mod GiB = 0 Then Return (n \ GiB).ToString(CultureInfo.InvariantCulture) & " GiB"
        If n >= GiB Then Return (n / CDbl(GiB)).ToString("0.#", CultureInfo.InvariantCulture) & " GiB"
        Return Math.Max(1L, n >> 20).ToString(CultureInfo.InvariantCulture) & " MiB"
    End Function

    Public Function DefaultOrder(a As DiskRecord, b As DiskRecord) As Integer
        If a.IsMounted <> b.IsMounted Then Return If(a.IsMounted, -1, 1)
        If a.IsMounted Then
            Dim c = String.Compare(a.Letter, b.Letter, StringComparison.OrdinalIgnoreCase)
            If c <> 0 Then Return c
        End If
        Dim n = String.Compare(a.BaseName, b.BaseName, StringComparison.CurrentCultureIgnoreCase)
        If n <> 0 Then Return n
        Return String.Compare(a.Path, b.Path, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Function KindOf(a As DiskAction) As DiskActionKind
        Select Case a
            Case DiskAction.OpenDrive, DiskAction.ShowInFolder, DiskAction.CopyPath, DiskAction.Refresh, DiskAction.Autostart
                Return DiskActionKind.Local
            Case DiskAction.NewDisk, DiskAction.Export, DiskAction.Compact, DiskAction.Grow, DiskAction.Seal,
                 DiskAction.Clone, DiskAction.ChangePassword
                Return DiskActionKind.Delegated
            Case DiskAction.Format, DiskAction.Destroy
                Return DiskActionKind.Destructive
        End Select
        Return DiskActionKind.Quick
    End Function

    Public Function VerbOf(a As DiskAction) As String
        Select Case a
            Case DiskAction.ShareDisk, DiskAction.UnshareDisk : Return "share"
            Case DiskAction.OpenShared : Return "open"
            Case DiskAction.CloseShared : Return "close"
            Case DiskAction.ShareAutoOn, DiskAction.ShareAutoOff : Return "autostart"
            Case DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.MountAs, DiskAction.MountImage : Return "mount"
            Case DiskAction.Unmount, DiskAction.UnmountImage : Return "unmount"
            Case DiskAction.SaveNow : Return "save"
            Case DiskAction.Info : Return "info"
            Case DiskAction.Verify : Return "verify"
            Case DiskAction.CheckVolume, DiskAction.RepairVolume : Return "chkdsk"
            Case DiskAction.AutoOn, DiskAction.AutoOff : Return "auto"
            Case DiskAction.AddToList : Return "add"
            Case DiskAction.Forget : Return "forget"
            Case DiskAction.NewDisk : Return "new"
            Case DiskAction.Export : Return "export"
            Case DiskAction.Compact : Return "compact"
            Case DiskAction.Grow : Return "grow"
            Case DiskAction.Seal : Return "seal"
            Case DiskAction.Clone : Return "clone"
            Case DiskAction.ChangePassword : Return "pass"
            Case DiskAction.Format : Return "format"
            Case DiskAction.Destroy : Return "destroy"
            Case DiskAction.ImageToFile : Return "image"
            Case DiskAction.Adopt : Return "adopt"
        End Select
        Return ""
    End Function

    Public Function JobKeyOf(a As DiskAction) As String
        If KindOf(a) <> DiskActionKind.Delegated AndAlso KindOf(a) <> DiskActionKind.Destructive Then Return ""
        Return "rail_job_vd_" & VerbOf(a)
    End Function

    Public Function Elevates(a As DiskAction) As Boolean
        Return DiskCommands.NeedsTransport(VerbOf(a))
    End Function

    Public Function Serial(a As DiskAction) As Boolean
        Return a <> DiskAction.Info AndAlso a <> DiskAction.Verify
    End Function

    Public Function IsGlobal(a As DiskAction) As Boolean
        Return a = DiskAction.NewDisk OrElse a = DiskAction.MountImage OrElse a = DiskAction.Refresh OrElse
               a = DiskAction.Autostart OrElse a = DiskAction.Adopt
    End Function

    Public Function AppliesToMany(a As DiskAction) As Boolean
        Select Case a
            Case DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.Unmount, DiskAction.UnmountImage,
                 DiskAction.OpenDrive, DiskAction.SaveNow, DiskAction.Info, DiskAction.Verify, DiskAction.Forget
                Return True
        End Select
        Return False
    End Function

    Public Function LabelKey(a As DiskAction, r As DiskRecord) As String
        Select Case a
            Case DiskAction.ShareDisk : Return "vd_share_register"
            Case DiskAction.OpenShared : Return "vd_share_open"
            Case DiskAction.CloseShared : Return "vd_share_close"
            Case DiskAction.UnshareDisk : Return "vd_share_remove"
            Case DiskAction.ShareAutoOn : Return "vd_share_auto_on"
            Case DiskAction.ShareAutoOff : Return "vd_share_auto_off"
            Case DiskAction.Mount : Return "vd_mgr_act_mount"
            Case DiskAction.MountReadOnly : Return "vd_mgr_act_mount_ro"
            Case DiskAction.MountAs : Return "vd_mgr_act_mount_as"
            Case DiskAction.Unmount : Return "vd_mgr_act_unmount"
            Case DiskAction.UnmountImage : Return "vd_mgr_act_unmount_image"
            Case DiskAction.OpenDrive : Return "vd_mgr_act_open"
            Case DiskAction.SaveNow : Return "vd_mgr_act_save"
            Case DiskAction.Info : Return "vd_mgr_act_info"
            Case DiskAction.Verify : Return "vd_mgr_act_verify"
            Case DiskAction.CheckVolume : Return "vd_mgr_act_chkdsk"
            Case DiskAction.RepairVolume : Return "vd_mgr_act_repair"
            Case DiskAction.AutoOn : Return "vd_mgr_act_auto_on"
            Case DiskAction.AutoOff : Return "vd_mgr_act_auto_off"
            Case DiskAction.Autostart : Return "vd_mgr_act_autostart"
            Case DiskAction.AddToList : Return "vd_mgr_act_add"
            Case DiskAction.Forget : Return "vd_mgr_act_forget"
            Case DiskAction.ShowInFolder : Return "vd_mgr_act_show_folder"
            Case DiskAction.CopyPath : Return "vd_mgr_act_copy_path"
            Case DiskAction.NewDisk : Return "vd_mgr_act_new"
            Case DiskAction.MountImage : Return "vd_mgr_act_mount_image"
            Case DiskAction.Export : Return "vd_mgr_act_export"
            Case DiskAction.Compact : Return "vd_mgr_act_compact"
            Case DiskAction.Grow : Return "vd_mgr_act_grow"
            Case DiskAction.Seal : Return "vd_mgr_act_seal"
            Case DiskAction.Clone : Return "vd_mgr_act_clone"
            Case DiskAction.ChangePassword : Return "vd_mgr_act_pass"
            Case DiskAction.Format : Return "vd_mgr_act_format"
            Case DiskAction.Destroy : Return "vd_mgr_act_destroy"
            Case DiskAction.ImageToFile : Return "vd_mgr_act_image"
            Case DiskAction.Adopt : Return "vd_mgr_act_adopt"
        End Select
        Return "vd_mgr_act_refresh"
    End Function

    Public Function WhyNot(a As DiskAction, r As DiskRecord, state As DiskRowState, ctx As DiskContext) As String
        Dim why = WhyNotCore(a, r, state, ctx)
        If r IsNot Nothing AndAlso r.IsPartition Then
            Select Case why
                Case "vd_mgr_why_missing" : Return "vd_part_why_missing"
                Case "vd_mgr_why_different" : Return "vd_part_why_different"
            End Select
        End If
        Return why
    End Function

    Private Function PartitionWhy(a As DiskAction, r As DiskRecord, state As DiskRowState) As String
        Select Case a
            Case DiskAction.Compact, DiskAction.Grow : Return "vd_part_why_fixed_size"
            Case DiskAction.CheckVolume, DiskAction.RepairVolume : Return "vd_part_why_no_chkdsk"
            Case DiskAction.Export, DiskAction.Seal, DiskAction.Clone, DiskAction.ChangePassword, DiskAction.Format
                Return "vd_part_why_job_page"
            Case DiskAction.AddToList
                If Not r.Registered Then Return "vd_part_why_adopt"
            Case DiskAction.ImageToFile
                If r.IsMounted Then Return "vd_mgr_why_mounted"
                Return FileWhy(state)
        End Select
        Return Nothing
    End Function

    Private Function WhyNotCore(a As DiskAction, r As DiskRecord, state As DiskRowState, ctx As DiskContext) As String
        If ctx Is Nothing Then ctx = New DiskContext()
        Select Case a
            Case DiskAction.NewDisk, DiskAction.Refresh : Return ""
            Case DiskAction.Adopt : Return If(ctx.Packaged, "vd_part_store", "")
            Case DiskAction.MountImage : Return If(ctx.Packaged, "vd_packaged", "")
            Case DiskAction.Autostart : Return If(ctx.Packaged, "vd_packaged", "")
        End Select
        If r Is Nothing Then Return "vd_mgr_why_no_selection"
        Select Case a
            Case DiskAction.CopyPath : Return ""
            Case DiskAction.ShowInFolder
                If r.IsPartition Then Return "vd_part_why_no_file"
                Return If(r.FileState = "missing" AndAlso Not r.IsImage, "vd_mgr_why_missing", "")
        End Select
        If state = DiskRowState.Busy Then Return "vd_mgr_why_busy"
        If IsSharing(a) Then
            If r.IsImage Then Return "vd_mgr_why_image"
            If r.IsPartition Then Return "vd_share_partition"
            If ctx.Packaged Then Return "vd_share_store"
            If a = DiskAction.ShareDisk Then
                If Not r.Registered Then Return "vd_mgr_why_not_registered"
                If r.IsShared Then Return "vd_share_already"
                If r.Protection = DiskProtection.Unknown Then Return "vd_mgr_why_unreadable"
                Return FileWhy(state)
            End If
            If ctx.FMSAvailability <> "ready" Then Return "vd_share_unavailable"
            If Not r.IsShared Then Return "vd_share_not_registered"
            If r.Holder = "unknown" OrElse r.SharedState = "unknown" OrElse r.SharedState = "" Then Return "vd_share_unknown"
            If r.IsMounted Then Return "vd_mgr_why_mounted"
            If r.SharedState = "opening" OrElse r.SharedState = "closing" Then Return "vd_mgr_why_busy"
            If a = DiskAction.OpenShared Then
                If r.SharedState = "open" Then Return "vd_share_already_open"
                Return FileWhy(state)
            End If
            If a = DiskAction.ShareAutoOn Then
                If r.Autostart Then Return "vd_mgr_why_auto_on_already"
                Return FileWhy(state)
            End If
            If a = DiskAction.ShareAutoOff AndAlso Not r.Autostart Then Return "vd_mgr_why_auto_off_already"
            Return ""
        End If
        If r.IsImage Then
            Select Case a
                Case DiskAction.UnmountImage : Return If(ctx.Packaged, "vd_packaged", "")
                Case DiskAction.OpenDrive : Return ""
            End Select
            Return "vd_mgr_why_image"
        End If
        If r.IsPartition Then
            Dim pw = PartitionWhy(a, r, state)
            If pw IsNot Nothing Then Return pw
        End If
        Dim mounted = r.IsMounted
        Select Case a
            Case DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.MountAs
                If ctx.Packaged Then Return "vd_packaged"
                If mounted Then Return "vd_mgr_why_already_mounted"
                If r.IsHeldByFMS Then Return "vd_mgr_why_held_by_fms"
                Dim fw = FileWhy(state)
                If fw <> "" Then Return fw
                Return TransportWhy(ctx)
            Case DiskAction.Unmount
                If ctx.Packaged Then Return "vd_packaged"
                If Not mounted Then Return "vd_block_not_mounted"
                Return ""
            Case DiskAction.UnmountImage : Return "vd_mgr_why_not_image"
            Case DiskAction.OpenDrive
                If Not mounted Then Return "vd_block_not_mounted"
                If state = DiskRowState.ServerGone Then Return "vd_mgr_why_server_gone"
                Return ""
            Case DiskAction.SaveNow
                If ctx.Packaged Then Return "vd_packaged"
                If Not mounted Then Return "vd_block_not_mounted"
                If state = DiskRowState.ServerGone Then Return "vd_mgr_why_server_gone"
                If Not r.IsRam Then Return "vd_mgr_why_not_ram"
                If r.ReadOnly Then Return "vd_mgr_why_read_only"
                Return ""
            Case DiskAction.Info
                If state = DiskRowState.Missing Then Return "vd_mgr_why_missing"
                Return ""
            Case DiskAction.Verify
                If mounted Then Return "vd_mgr_why_mounted"
                Return FileWhy(state)
            Case DiskAction.CheckVolume, DiskAction.RepairVolume
                If ctx.Packaged Then Return "vd_packaged"
                Dim roUncleanRepair = (a = DiskAction.RepairVolume AndAlso mounted AndAlso r.ReadOnly AndAlso r.ServerAlive AndAlso
                                       r.Clean.HasValue AndAlso Not r.Clean.Value AndAlso Not String.Equals(r.Profile, "sealed", StringComparison.OrdinalIgnoreCase))
                If mounted AndAlso Not roUncleanRepair Then Return "vd_mgr_why_mounted"
                If r.IsHeldByFMS Then Return "vd_mgr_why_held_by_fms"
                Dim fw = FileWhy(state)
                If fw <> "" Then Return fw
                If a = DiskAction.RepairVolume AndAlso Not NeedsRepair(r, state) Then Return "vd_mgr_why_not_unclean"
                Return TransportWhy(ctx)
            Case DiskAction.AutoOn
                If ctx.Packaged Then Return "vd_packaged"
                If Not r.Registered Then Return "vd_mgr_why_not_registered"
                If r.AutoMount Then Return "vd_mgr_why_auto_on_already"
                Dim fw = FileWhy(state)
                If fw <> "" Then Return fw
                If r.Protection = DiskProtection.Encrypted Then Return "vd_mgr_why_encrypted_auto"
                Return ""
            Case DiskAction.AutoOff
                If ctx.Packaged Then Return "vd_packaged"
                If Not r.Registered Then Return "vd_mgr_why_not_registered"
                If Not r.AutoMount Then Return "vd_mgr_why_auto_off_already"
                Return ""
            Case DiskAction.AddToList
                If r.Registered Then Return "vd_mgr_why_registered"
                Return FileWhy(state)
            Case DiskAction.Forget
                If Not r.Registered Then Return "vd_mgr_why_not_registered"
                Return ""
            Case DiskAction.Export, DiskAction.Seal, DiskAction.Clone
                Return FileWhy(state)
            Case DiskAction.Compact, DiskAction.Grow
                If mounted Then Return "vd_mgr_why_mounted"
                Return FileWhy(state)
            Case DiskAction.ChangePassword
                If mounted Then Return "vd_mgr_why_mounted"
                Dim fw = FileWhy(state)
                If fw <> "" Then Return fw
                If r.Protection = DiskProtection.Obfuscated Then Return "vd_block_pass_obfuscated"
                Return ""
            Case DiskAction.Format
                If ctx.Packaged Then Return "vd_packaged"
                If mounted Then Return "vd_mgr_why_mounted"
                Return FileWhy(state)
            Case DiskAction.Destroy
                If mounted Then Return "vd_mgr_why_mounted"
                If state = DiskRowState.Missing Then Return "vd_mgr_why_missing"
                Return ""
            Case DiskAction.ImageToFile
                Return "vd_part_why_not_partition"
        End Select
        Return ""
    End Function

    Public Function HiddenInBuild(a As DiskAction, ctx As DiskContext) As Boolean
        If ctx Is Nothing OrElse Not ctx.Packaged Then Return False
        If IsSharing(a) Then Return True
        Select Case a
            Case DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.MountAs, DiskAction.MountImage,
                 DiskAction.Unmount, DiskAction.UnmountImage, DiskAction.SaveNow,
                 DiskAction.AutoOn, DiskAction.AutoOff, DiskAction.Autostart, DiskAction.Format,
                 DiskAction.CheckVolume, DiskAction.RepairVolume, DiskAction.ImageToFile, DiskAction.Adopt
                Return True
        End Select
        Return False
    End Function

    Private Function FileWhy(state As DiskRowState) As String
        Select Case state
            Case DiskRowState.Missing : Return "vd_mgr_why_missing"
            Case DiskRowState.Different : Return "vd_mgr_why_different"
            Case DiskRowState.Unreadable : Return "vd_mgr_why_unreadable"
        End Select
        Return ""
    End Function

    Public Function TransportWhy(ctx As DiskContext) As String
        If ctx.Packaged Then Return "vd_packaged"
        If ctx.TransportReady Then Return ""
        Select Case ctx.TransportReason
            Case "initiator_missing" : Return "vd_mgr_why_initiator_missing"
            Case "initiator_disabled" : Return "vd_mgr_why_initiator_disabled"
        End Select
        Return ""
    End Function

    Public Function WhyNotAll(a As DiskAction, rows As IList(Of DiskRecord), states As IList(Of DiskRowState), ctx As DiskContext) As String
        If IsGlobal(a) OrElse rows Is Nothing OrElse rows.Count = 0 Then Return WhyNot(a, Nothing, DiskRowState.NotMounted, ctx)
        If rows.Count > 1 AndAlso Not AppliesToMany(a) Then Return "vd_mgr_why_one_at_a_time"
        Dim first As String = Nothing
        Dim anyOk = False
        For i = 0 To rows.Count - 1
            Dim why = WhyNot(a, rows(i), states(i), ctx)
            If why = "" Then
                anyOk = True
            ElseIf first Is Nothing Then
                first = why
            ElseIf first <> why Then
                first = "vd_mgr_why_mixed"
            End If
        Next
        If first Is Nothing Then Return ""
        Return If(anyOk, "vd_mgr_why_mixed", first)
    End Function

    Public Function DefaultAction(state As DiskRowState) As DiskAction?
        Select Case state
            Case DiskRowState.NotMounted, DiskRowState.Unclean : Return DiskAction.Mount
            Case DiskRowState.Mounted, DiskRowState.Unsaved, DiskRowState.Image : Return DiskAction.OpenDrive
        End Select
        Return Nothing
    End Function

    Public Function QuickCommand(a As DiskAction, r As DiskRecord, o As DiskOptions) As List(Of String)
        If o Is Nothing Then o = New DiskOptions()
        o.Protection = r.Protection
        Select Case a
            Case DiskAction.ShareDisk
                o.ShareOn = True
                If r.Profile = "sealed" Then o.ReadOnly = True
                Return DiskCommands.Build("share", r.Target, o)
            Case DiskAction.UnshareDisk
                Return DiskCommands.Build("share", r.Target, New DiskOptions With {.ShareOn = False})
            Case DiskAction.OpenShared, DiskAction.CloseShared
                Return DiskCommands.Build(VerbOf(a), r.Target, o)
            Case DiskAction.ShareAutoOn, DiskAction.ShareAutoOff
                o.ShareOn = (a = DiskAction.ShareAutoOn)
                Return DiskCommands.Build("autostart", r.Target, o)
            Case DiskAction.Mount, DiskAction.MountAs
                Return DiskCommands.Build("mount", r.Target, o)
            Case DiskAction.MountReadOnly
                o.ReadOnly = True
                Return DiskCommands.Build("mount", r.Target, o)
            Case DiskAction.MountImage
                o.Protection = DiskProtection.Unknown
                o.HasCredential = False
                Return DiskCommands.Build("mount", r.Path, o)
            Case DiskAction.Unmount, DiskAction.UnmountImage
                Return DiskCommands.Build("unmount", r.Letter, New DiskOptions())
            Case DiskAction.SaveNow
                Return DiskCommands.Build("save", r.Letter, New DiskOptions())
            Case DiskAction.Info
                Return DiskCommands.Build("info", r.Target, New DiskOptions())
            Case DiskAction.Verify
                Return DiskCommands.Build("verify", r.Target, o)
            Case DiskAction.CheckVolume, DiskAction.RepairVolume
                o.Repair = (a = DiskAction.RepairVolume)
                Return DiskCommands.Build("chkdsk", r.Target, o)
            Case DiskAction.AutoOn
                Return DiskCommands.Build("auto", r.Target, New DiskOptions With {.AutoOn = True})
            Case DiskAction.AutoOff
                Return DiskCommands.Build("auto", r.Target, New DiskOptions With {.AutoOn = False})
            Case DiskAction.ImageToFile
                Return PartitionCommands.Image(r.Target, o.Dest)
            Case DiskAction.AddToList
                Return DiskCommands.Build("add", r.Path, New DiskOptions With {.Remember = True, .Name = o.Name})
            Case DiskAction.Forget
                Return DiskCommands.Build("add", r.Name, New DiskOptions With {.Remember = False})
        End Select
        Return Nothing
    End Function

    Public Function AsksPassword(a As DiskAction, r As DiskRecord) As Boolean
        If r Is Nothing OrElse r.IsImage OrElse r.Protection <> DiskProtection.Encrypted Then Return False
        Select Case a
            Case DiskAction.Mount, DiskAction.MountReadOnly, DiskAction.MountAs, DiskAction.Verify, DiskAction.OpenShared, DiskAction.ShareAutoOn,
                 DiskAction.CheckVolume, DiskAction.RepairVolume
                Return True
        End Select
        Return False
    End Function

    Public Function IsSharing(a As DiskAction) As Boolean
        Return a = DiskAction.ShareDisk OrElse a = DiskAction.OpenShared OrElse a = DiskAction.CloseShared OrElse
               a = DiskAction.UnshareDisk OrElse a = DiskAction.ShareAutoOn OrElse a = DiskAction.ShareAutoOff
    End Function

    Private ReadOnly NameSpelling As New Regex("^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$", RegexOptions.CultureInvariant)

    Public Function IsUsableName(name As String) As Boolean
        Dim n = If(name, "").Trim()
        Return NameSpelling.IsMatch(n) AndAlso Not TargetPath.IsDriveToken(n)
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return v
        Return key
    End Function

End Module

Public NotInheritable Class DiskSharingStep
    Public Action As DiskAction
    Public Options As DiskOptions
End Class

Public Module DiskSharing

    Public Async Function RunSteps(steps As IList(Of DiskSharingStep), execute As Func(Of DiskSharingStep, Task(Of Boolean))) As Task(Of Boolean)
        For Each item In steps
            If Not Await execute(item) Then Return False
        Next
        Return True
    End Function

    Public Function Plan(r As DiskRecord, o As DiskOptions, disableAuto As Boolean, openNow As Boolean) As List(Of DiskSharingStep)
        Dim steps As New List(Of DiskSharingStep)()
        If r.AutoMount Then
            If Not disableAuto Then Return Nothing
            steps.Add(New DiskSharingStep With {.Action = DiskAction.AutoOff, .Options = New DiskOptions()})
        End If
        If r.IsMounted Then steps.Add(New DiskSharingStep With {.Action = DiskAction.Unmount, .Options = New DiskOptions()})
        steps.Add(New DiskSharingStep With {.Action = DiskAction.ShareDisk, .Options = o})
        If openNow Then steps.Add(New DiskSharingStep With {.Action = DiskAction.OpenShared, .Options = New DiskOptions With {.HasCredential = o.HasCredential}})
        Return steps
    End Function

    Public Function SameTarget(expected As DiskRecord, actual As DiskRecord) As Boolean
        Return actual IsNot Nothing AndAlso expected.ContainerId <> "" AndAlso
               String.Equals(expected.ContainerId, actual.ContainerId, StringComparison.OrdinalIgnoreCase) AndAlso
               String.Equals(expected.Path, actual.Path, StringComparison.OrdinalIgnoreCase) AndAlso
               Not actual.IsPartition AndAlso Not actual.IsImage
    End Function

    Public Function BeforeStep(stepAction As DiskAction, expected As DiskRecord, actual As DiskRecord, s As DiskSnapshot) As String
        If s Is Nothing OrElse s.FMSAvailability <> "ready" Then Return "vd_share_unavailable"
        If s.Packaged Then Return "vd_share_store"
        If Not SameTarget(expected, actual) Then Return "vd_share_changed"
        If stepAction = DiskAction.Unmount Then
            If Not actual.IsMounted OrElse actual.Letter <> expected.Letter OrElse actual.IsShared OrElse actual.AutoMount Then Return "vd_share_changed"
        ElseIf stepAction = DiskAction.AutoOff Then
            If actual.IsShared Then Return "vd_share_changed"
        ElseIf stepAction = DiskAction.ShareDisk Then
            If actual.IsMounted OrElse actual.IsShared OrElse actual.AutoMount OrElse actual.FileState <> "ok" Then Return "vd_share_changed"
        Else
            Dim why = DiskStates.WhyNot(stepAction, actual, DiskStates.StateOf(actual, ""),
                                        New DiskContext With {.Packaged = s.Packaged, .FMSAvailability = s.FMSAvailability})
            If why <> "" Then Return why
        End If
        Return ""
    End Function

End Module

Public Module DiskAutostart

    Public Function GuardWordKey(g As DiskGuardState) As String
        If g Is Nothing OrElse Not g.Installed Then Return "vd_auto_guard_off"
        Return If(g.Running, "vd_auto_guard_on_running", "vd_auto_guard_on_stale")
    End Function

    Public Function GuardRunLines(g As DiskGuardState, dict As Dictionary(Of String, String)) As List(Of String)
        Dim out As New List(Of String)()
        If g Is Nothing OrElse Not g.LastRun.HasValue Then
            out.Add(T(dict, "vd_auto_guard_run_never"))
            Return out
        End If
        Dim at = g.LastRun.Value.LocalDateTime.ToString("g", CultureInfo.CurrentCulture)
        Dim rows = g.Containers
        If rows.Count = 0 Then
            out.Add(Localization.Format(T(dict, "vd_auto_guard_run_when_fmt"), at) & " " & T(dict, "vd_auto_guard_run_empty"))
            Return out
        End If
        Dim containers = rows.Where(Function(r) r.Action = "unmount").Count()
        Dim closed = rows.Where(Function(r) r.Action = "unmount" AndAlso r.Outcome = "unmounted").Count()
        If rows.All(Function(r) r.Outcome = "saved" OrElse r.Outcome = "unmounted") Then
            out.Add(Localization.Format(T(dict, "vd_auto_guard_run_ok_fmt"), at, containers))
            Return out
        End If
        out.Add(Localization.Format(T(dict, "vd_auto_guard_run_left_fmt"), at, closed, containers))
        For Each r In rows
            If r.Outcome = "saved" OrElse r.Outcome = "unmounted" Then Continue For
            Dim word = T(dict, If(r.Outcome = "unfinished", "vd_auto_guard_outcome_unfinished", "vd_auto_guard_outcome_skipped"))
            Dim line = If(r.Name <> "", r.Name, r.Path) & ": " & word
            If r.Reason <> "" Then line &= " - " & r.Reason
            out.Add(line)
        Next
        Return out
    End Function

    Public Function RowWordKey(r As DiskRecord) As String
        Return If(r.AutoMount, "vd_auto_row_on", "vd_auto_row_off")
    End Function

    Friend Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return Localization.T(key)
    End Function

End Module

Public Enum DiskCommand
    Perform
    Add
    Help
    MainWindow
    Filter
    ClearFilter
    SelectAll
    CopyPath
    ContextMenu
    DefaultAction
    NextPane
    PreviousPane
End Enum

Public NotInheritable Class DiskShortcut
    Public ReadOnly ChordKey As Key
    Public ReadOnly Modifiers As ModifierKeys
    Public ReadOnly Command As DiskCommand
    Public ReadOnly Action As DiskAction?
    Public ReadOnly LabelKey As String
    Public ReadOnly ListOnly As Boolean
    Public ReadOnly OnHelpButton As Boolean

    Public Sub New(chordKey As Key, modifiers As ModifierKeys, command As DiskCommand, action As DiskAction?,
                   labelKey As String, listOnly As Boolean, Optional onHelpButton As Boolean = False)
        Me.ChordKey = chordKey
        Me.Modifiers = modifiers
        Me.Command = command
        Me.Action = action
        Me.LabelKey = labelKey
        Me.ListOnly = listOnly
        Me.OnHelpButton = onHelpButton
    End Sub
End Class

Public Module DiskShortcuts

    Public ReadOnly All As DiskShortcut() = {
        New DiskShortcut(Key.N, ModifierKeys.Control, DiskCommand.Perform, DiskAction.NewDisk, "vd_mgr_act_new", False),
        New DiskShortcut(Key.O, ModifierKeys.Control Or ModifierKeys.Shift, DiskCommand.MainWindow, Nothing, "vd_mgr_btn_main", False),
        New DiskShortcut(Key.O, ModifierKeys.Control, DiskCommand.Add, Nothing, "vd_mgr_btn_add", False),
        New DiskShortcut(Key.M, ModifierKeys.Control, DiskCommand.Perform, DiskAction.Mount, "vd_mgr_act_mount", False),
        New DiskShortcut(Key.M, ModifierKeys.Control Or ModifierKeys.Shift, DiskCommand.Perform, DiskAction.MountReadOnly, "vd_mgr_act_mount_ro", False),
        New DiskShortcut(Key.U, ModifierKeys.Control, DiskCommand.Perform, DiskAction.Unmount, "vd_mgr_act_unmount", False),
        New DiskShortcut(Key.E, ModifierKeys.Control, DiskCommand.Perform, DiskAction.OpenDrive, "vd_mgr_act_open", False),
        New DiskShortcut(Key.S, ModifierKeys.Control, DiskCommand.Perform, DiskAction.SaveNow, "vd_mgr_act_save", False),
        New DiskShortcut(Key.S, ModifierKeys.Control Or ModifierKeys.Shift, DiskCommand.Perform, DiskAction.ShareDisk, "vd_share_register", False),
        New DiskShortcut(Key.I, ModifierKeys.Control, DiskCommand.Perform, DiskAction.Info, "vd_mgr_act_info", False),
        New DiskShortcut(Key.V, ModifierKeys.Control Or ModifierKeys.Shift, DiskCommand.Perform, DiskAction.Verify, "vd_mgr_act_verify", False),
        New DiskShortcut(Key.Return, ModifierKeys.None, DiskCommand.DefaultAction, Nothing, "vd_mgr_key_default", True),
        New DiskShortcut(Key.Delete, ModifierKeys.None, DiskCommand.Perform, DiskAction.Forget, "vd_mgr_act_forget", True),
        New DiskShortcut(Key.C, ModifierKeys.Control, DiskCommand.CopyPath, Nothing, "vd_mgr_act_copy_path", True),
        New DiskShortcut(Key.A, ModifierKeys.Control, DiskCommand.SelectAll, Nothing, "vd_mgr_key_select_all", True),
        New DiskShortcut(Key.Apps, ModifierKeys.None, DiskCommand.ContextMenu, Nothing, "vd_mgr_key_menu", True, True),
        New DiskShortcut(Key.F10, ModifierKeys.Shift, DiskCommand.ContextMenu, Nothing, "vd_mgr_key_menu", True, True),
        New DiskShortcut(Key.F5, ModifierKeys.None, DiskCommand.Perform, DiskAction.Refresh, "vd_mgr_act_refresh", False),
        New DiskShortcut(Key.F, ModifierKeys.Control, DiskCommand.Filter, Nothing, "vd_mgr_key_filter", False),
        New DiskShortcut(Key.Escape, ModifierKeys.None, DiskCommand.ClearFilter, Nothing, "vd_mgr_key_clear_filter", False),
        New DiskShortcut(Key.F1, ModifierKeys.None, DiskCommand.Help, Nothing, "vd_mgr_key_help", False),
        New DiskShortcut(Key.F6, ModifierKeys.None, DiskCommand.NextPane, Nothing, "vd_mgr_key_pane", False),
        New DiskShortcut(Key.F6, ModifierKeys.Shift, DiskCommand.PreviousPane, Nothing, "vd_mgr_key_pane", False)
    }

    Public Function KeyText(chordKey As Key, modifiers As ModifierKeys) As String
        Dim parts As New List(Of String)()
        If (modifiers And ModifierKeys.Control) <> 0 Then parts.Add("Ctrl")
        If (modifiers And ModifierKeys.Shift) <> 0 Then parts.Add("Shift")
        If (modifiers And ModifierKeys.Alt) <> 0 Then parts.Add("Alt")
        Select Case chordKey
            Case Key.Delete : parts.Add("Delete")
            Case Key.Escape : parts.Add("Esc")
            Case Key.Return : parts.Add("Enter")
            Case Key.Apps : parts.Add("Menu")
            Case Else : parts.Add(chordKey.ToString())
        End Select
        Return String.Join("+", parts.ToArray())
    End Function

    Public Function TextFor(a As DiskAction) As String
        Dim wanted = If(a = DiskAction.UnmountImage, DiskAction.Unmount, a)
        For Each s In All
            If s.Command = DiskCommand.Perform AndAlso s.Action.HasValue AndAlso s.Action.Value = wanted Then
                Return KeyText(s.ChordKey, s.Modifiers)
            End If
        Next
        Return ""
    End Function

    Public Function Suffix(a As DiskAction) As String
        Dim t = TextFor(a)
        Return If(t = "", "", " (" & t & ")")
    End Function

    Public Function HelpRows() As List(Of KeyValuePair(Of String, String))
        Dim out As New List(Of KeyValuePair(Of String, String))()
        Dim at As New Dictionary(Of String, Integer)(StringComparer.Ordinal)
        For Each s In All
            Dim t = KeyText(s.ChordKey, s.Modifiers)
            If at.ContainsKey(s.LabelKey) Then
                out(at(s.LabelKey)) = New KeyValuePair(Of String, String)(out(at(s.LabelKey)).Key & " / " & t, s.LabelKey)
            Else
                at(s.LabelKey) = out.Count
                out.Add(New KeyValuePair(Of String, String)(t, s.LabelKey))
            End If
        Next
        Return out
    End Function

End Module

Public Module DiskHelpLinks

    Public ReadOnly Property All As KeyValuePair(Of String, String)()
        Get
            Return New KeyValuePair(Of String, String)() {
                New KeyValuePair(Of String, String)("vd_help_menu_guide", Links.GuideAddress(Links.DiskGuide)),
                New KeyValuePair(Of String, String)("vd_help_menu_share_guide", Links.GuideAddress(Links.ShareGuide)),
                New KeyValuePair(Of String, String)("vd_help_menu_guides", Links.GuideAddress(Links.Guides)),
                New KeyValuePair(Of String, String)("vd_help_menu_site", Links.Site),
                New KeyValuePair(Of String, String)("vd_help_menu_docs", Links.Readme),
                New KeyValuePair(Of String, String)("vd_help_menu_issues", Links.Issues)
            }
        End Get
    End Property

End Module

Public Module DiskProbe

    Friend Enabled As Boolean = True
    Private Const TimeoutMs As Integer = 8000

    Public Function Info(path As String) As ContainerFacts
        If Not Enabled OrElse String.IsNullOrEmpty(path) Then Return ContainerFacts.Unknown(path)
        Try
            If Not File.Exists(path) Then Return ContainerFacts.Unknown(path)
            Dim psi = CliRunner.NewStartInfo(CliRunner.LocateCLI(),
                                             ArgQuoting.JoinArgs(New String() {"--no-history", path, "info"}),
                                             CliRunner.GetAppDataDir(), False)
            Dim sb As New StringBuilder()
            Dim gate As New Object()
            Using p As New Process With {.StartInfo = psi}
                AddHandler p.OutputDataReceived, Sub(s, e)
                                                     If e.Data Is Nothing Then Return
                                                     SyncLock gate
                                                         sb.AppendLine(e.Data)
                                                     End SyncLock
                                                 End Sub
                AddHandler p.ErrorDataReceived, Sub(s, e)
                                                End Sub
                p.Start()
                ChildJob.Assign(p)
                p.BeginOutputReadLine()
                p.BeginErrorReadLine()
                Try
                    p.StandardInput.Close()
                Catch
                End Try
                If Not p.WaitForExit(TimeoutMs) Then
                    Try
                        p.Kill()
                    Catch
                    End Try
                    Return ContainerFacts.Unknown(path)
                End If
                p.WaitForExit()
                SyncLock gate
                    Return ContainerFacts.Parse(path, sb.ToString(), p.ExitCode)
                End SyncLock
            End Using
        Catch ex As Exception
            ShellLog.Write("read the container's header", ex)
            Return ContainerFacts.Unknown(path)
        End Try
    End Function

End Module

Public Module DiskRoute

    Public Enum StartMode
        None
        Mount
        MountReadOnly
        Unmount
        Info
        Verify
        Compact
        ChangePassword
        Seal
        Export
    End Enum

    Public Enum RouteAction
        OpenDrive
        OpenPage
        ManagerAction
    End Enum

    Public NotInheritable Class Decision
        Public Property Action As RouteAction = RouteAction.OpenPage
        Public Property JobKey As String = "rail_job_vd_mount"
        Public Property Path As String = ""
        Public Property Letter As String = ""
        Public Property [ReadOnly] As Boolean = False
        Public Property AutoRun As Boolean = False
        Public Property Facts As ContainerFacts
        ' Set only with RouteAction.ManagerAction.
        Public Property ManagerAction As DiskAction = DiskAction.Info
    End Class

    Public Function ModeFrom(args As String()) As StartMode
        If args Is Nothing Then Return StartMode.None
        For Each a In args
            Select Case If(a, "").ToLowerInvariant()
                Case "--mount-ro" : Return StartMode.MountReadOnly
                Case "--unmount" : Return StartMode.Unmount
                Case "--mount" : Return StartMode.Mount
                Case "--info" : Return StartMode.Info
                Case "--verify" : Return StartMode.Verify
                Case "--compact" : Return StartMode.Compact
                Case "--password" : Return StartMode.ChangePassword
                Case "--seal" : Return StartMode.Seal
                Case "--export" : Return StartMode.Export
            End Select
        Next
        Return StartMode.None
    End Function

    Public Function Decide(path As String, mode As StartMode, facts As ContainerFacts, packaged As Boolean) As Decision
        If facts Is Nothing Then facts = ContainerFacts.Unknown(path)
        Dim d As New Decision With {.Path = path, .Facts = facts}

        If mode = StartMode.Unmount Then
            d.JobKey = "rail_job_vd_unmount"
            d.AutoRun = facts.Read AndAlso facts.IsMounted AndAlso Not packaged
            Return d
        End If

        ' These operations run through Disk Manager, which also says why one of them cannot run.
        Dim managed = ManagerActionOf(mode)
        If managed.HasValue Then
            d.Action = RouteAction.ManagerAction
            d.ManagerAction = managed.Value
            Return d
        End If

        If facts.IsMounted Then
            d.Action = RouteAction.OpenDrive
            d.Letter = facts.MountedLetter
            Return d
        End If

        d.JobKey = "rail_job_vd_mount"
        d.ReadOnly = (mode = StartMode.MountReadOnly)
        d.AutoRun = facts.Read AndAlso facts.Clean.HasValue AndAlso facts.Clean.Value AndAlso
                    facts.Protection = DiskProtection.Obfuscated AndAlso Not packaged
        Return d
    End Function

    Private Function ManagerActionOf(mode As StartMode) As DiskAction?
        Select Case mode
            Case StartMode.Info : Return DiskAction.Info
            Case StartMode.Verify : Return DiskAction.Verify
            Case StartMode.Compact : Return DiskAction.Compact
            Case StartMode.ChangePassword : Return DiskAction.ChangePassword
            Case StartMode.Seal : Return DiskAction.Seal
            Case StartMode.Export : Return DiskAction.Export
        End Select
        Return Nothing
    End Function

    Public Function IsContainer(path As String) As Boolean
        Return DiskCommands.IsFddPath(path)
    End Function

End Module
