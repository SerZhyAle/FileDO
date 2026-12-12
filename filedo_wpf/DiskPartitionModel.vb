Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Globalization
Imports System.Text
Imports System.Text.Json

' Pure WPF domain model for partition-backed virtual disks (`vd disks json` + partition command builders).

Public NotInheritable Class VdExtentInfo
    Public Property Offset As Long = 0
    Public Property Length As Long = 0
    Public Property Usable As Boolean = False
    Public Property Reason As String = ""
End Class

Public NotInheritable Class VdPartInfo
    Public Property Number As Integer = 0
    Public Property Guid As String = ""
    Public Property Offset As Long = 0
    Public Property Length As Long = 0
    Public Property Kind As String = ""
    Public Property FileDO As Boolean = False
    Public ReadOnly Property Letters As New List(Of String)()
    Public Property Registered As String = ""
End Class

Public NotInheritable Class VdDiskInfo
    Public Property Number As Integer = 0
    Public Property Guid As String = ""
    Public Property Model As String = ""
    Public Property Bus As String = ""
    Public Property Size As Long = 0
    Public Property Style As String = ""
    Public Property Online As Boolean = False
    Public Property Usable As Boolean = False
    Public Property Reason As String = ""
    Public Property Warning As String = ""
    Public ReadOnly Property Partitions As New List(Of VdPartInfo)()
    Public ReadOnly Property Free As New List(Of VdExtentInfo)()

    Public ReadOnly Property HasUsableFree As Boolean
        Get
            Return Usable AndAlso Free.Any(Function(f) f.Usable)
        End Get
    End Property
End Class

Public NotInheritable Class VdDisksDoc
    Public Const Schema As String = "filedo.vd-disks"
    Public Const KnownVersion As Integer = 1

    Public Property Available As Boolean = False
    Public Property Reason As String = ""
    Public ReadOnly Property Disks As New List(Of VdDiskInfo)()

    Public Shared Function Parse(output As String, ByRef problem As String) As VdDisksDoc
        problem = ""
        Dim line As String = Nothing
        For Each raw In If(output, "").Split(New String() {vbCrLf, vbLf}, StringSplitOptions.RemoveEmptyEntries)
            Dim t = raw.Trim()
            If t.StartsWith("{""schema""", StringComparison.Ordinal) Then
                line = t
                Exit For
            End If
        Next
        If line Is Nothing Then
            problem = "vd_part_read_failed"
            Return Nothing
        End If
        Try
            Using doc = JsonDocument.Parse(line)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object OrElse Str(root, "schema") <> Schema Then
                    problem = "vd_part_read_failed"
                    Return Nothing
                End If
                Dim ver = CInt(Num(root, "version"))
                If ver < 1 OrElse ver > KnownVersion Then
                    problem = "vd_part_read_failed"
                    Return Nothing
                End If
                Dim out As New VdDisksDoc With {
                    .Available = Bool(root, "available"),
                    .Reason = Str(root, "reason")
                }
                Dim disksEl As JsonElement
                If root.TryGetProperty("disks", disksEl) AndAlso disksEl.ValueKind = JsonValueKind.Array Then
                    For Each d In disksEl.EnumerateArray()
                        If d.ValueKind <> JsonValueKind.Object Then Continue For
                        Dim disk As New VdDiskInfo With {
                            .Number = CInt(Num(d, "number")),
                            .Guid = PartitionCommands.NormGuid(Str(d, "guid")),
                            .Model = Str(d, "model").Trim(),
                            .Bus = Str(d, "bus"),
                            .Size = CLng(Num(d, "size")),
                            .Style = Str(d, "style"),
                            .Online = Bool(d, "online"),
                            .Usable = Bool(d, "usable"),
                            .Reason = Str(d, "reason"),
                            .Warning = Str(d, "warning")
                        }
                        Dim partsEl As JsonElement
                        If d.TryGetProperty("partitions", partsEl) AndAlso partsEl.ValueKind = JsonValueKind.Array Then
                            For Each p In partsEl.EnumerateArray()
                                If p.ValueKind <> JsonValueKind.Object Then Continue For
                                Dim part As New VdPartInfo With {
                                    .Number = CInt(Num(p, "number")),
                                    .Guid = PartitionCommands.NormGuid(Str(p, "guid")),
                                    .Offset = CLng(Num(p, "offset")),
                                    .Length = CLng(Num(p, "length")),
                                    .Kind = Str(p, "kind"),
                                    .FileDO = Bool(p, "fileDO"),
                                    .Registered = Str(p, "registered")
                                }
                                Dim lettersEl As JsonElement
                                If p.TryGetProperty("letters", lettersEl) AndAlso lettersEl.ValueKind = JsonValueKind.Array Then
                                    For Each l In lettersEl.EnumerateArray()
                                        If l.ValueKind = JsonValueKind.String Then
                                            Dim s = l.GetString()
                                            If Not String.IsNullOrEmpty(s) Then part.Letters.Add(s)
                                        End If
                                    Next
                                End If
                                disk.Partitions.Add(part)
                            Next
                        End If
                        Dim freeEl As JsonElement
                        If d.TryGetProperty("free", freeEl) AndAlso freeEl.ValueKind = JsonValueKind.Array Then
                            For Each f In freeEl.EnumerateArray()
                                If f.ValueKind <> JsonValueKind.Object Then Continue For
                                disk.Free.Add(New VdExtentInfo With {
                                    .Offset = CLng(Num(f, "offset")),
                                    .Length = CLng(Num(f, "length")),
                                    .Usable = Bool(f, "usable"),
                                    .Reason = Str(f, "reason")
                                })
                            Next
                        End If
                        out.Disks.Add(disk)
                    Next
                End If
                Return out
            End Using
        Catch ex As Exception
            ShellLog.Write("read the list of disks", ex)
            problem = "vd_part_read_failed"
            Return Nothing
        End Try
    End Function

    Public Function FindPartition(guid As String, ByRef disk As VdDiskInfo, ByRef part As VdPartInfo) As Boolean
        Dim g = PartitionCommands.NormGuid(guid)
        disk = Nothing
        part = Nothing
        If g = "" Then Return False
        For Each d In Disks
            For Each p In d.Partitions
                If p.Guid = g Then
                    disk = d
                    part = p
                    Return True
                End If
            Next
        Next
        Return False
    End Function

    Public Function Unregistered() As List(Of KeyValuePair(Of VdDiskInfo, VdPartInfo))
        Dim out As New List(Of KeyValuePair(Of VdDiskInfo, VdPartInfo))()
        For Each d In Disks
            For Each p In d.Partitions
                If p.FileDO AndAlso p.Registered = "" AndAlso p.Guid <> "" Then
                    out.Add(New KeyValuePair(Of VdDiskInfo, VdPartInfo)(d, p))
                End If
            Next
        Next
        Return out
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
End Class

Public NotInheritable Class PartitionCommands

    Public Const MinBytes As Long = 64L << 20
    Public Const TimeoutMs As Integer = 20000

    Public Shared ReadOnly DisksArguments As String() = {"--no-history", "vd", "disks", "json"}

    Public Shared ReadOnly ReasonTokens As String() = {
        "mbr", "not-initialized", "offline", "read-only", "iscsi", "spaces", "usb",
        "removable", "bus", "dynamic", "spaces-member", "duplicate-guid",
        "no-entry-slot", "too-small", "unreadable"
    }

    Public Shared ReadOnly KindKeys As String() = {
        "vd_part_kind_data", "vd_part_kind_efi", "vd_part_kind_msr", "vd_part_kind_recovery",
        "vd_part_kind_ldm", "vd_part_kind_spaces", "vd_part_kind_filedo", "vd_part_kind_other"
    }

    Public Shared Function NormGuid(s As String) As String
        Return If(s, "").Trim().Trim("{"c, "}"c).ToUpperInvariant()
    End Function

    Public Shared Function ReasonKey(token As String) As String
        Dim t = If(token, "").Trim().ToLowerInvariant()
        If ReasonTokens.Contains(t) Then Return "vd_part_reason_" & t.Replace("-", "_")
        Return "vd_part_reason_other"
    End Function

    Public Shared Function KindKey(kind As String, isFileDO As Boolean) As String
        If isFileDO Then Return "vd_part_kind_filedo"
        Select Case If(kind, "").ToLowerInvariant()
            Case "basic-data" : Return "vd_part_kind_data"
            Case "efi" : Return "vd_part_kind_efi"
            Case "msr" : Return "vd_part_kind_msr"
            Case "recovery" : Return "vd_part_kind_recovery"
            Case "ldm-metadata", "ldm-data" : Return "vd_part_kind_ldm"
            Case "spaces", "spaces-replica" : Return "vd_part_kind_spaces"
            Case "filedo" : Return "vd_part_kind_filedo"
        End Select
        Return "vd_part_kind_other"
    End Function

    Public Shared Function OffsetText(n As Long) As String
        Return (n / CDbl(1L << 30)).ToString("0.00", CultureInfo.InvariantCulture) & " GiB"
    End Function

    Public Shared Function NewPart(diskGuid As String, sizeMiB As Long, offset As Long, profile As String, name As String,
                                   label As String, hasCredential As Boolean) As List(Of String)
        Dim a As New List(Of String) From {
            "vd", "new", "part", "disk:{" & NormGuid(diskGuid) & "}", "size",
            If(sizeMiB <= 0, "max", sizeMiB.ToString(CultureInfo.InvariantCulture) & "M"),
            "at", offset.ToString(CultureInfo.InvariantCulture), profile, "as", name
        }
        If Not String.IsNullOrWhiteSpace(label) Then
            a.Add("label")
            a.Add(label.Trim())
        End If
        a.Add(If(hasCredential, "pe:" & DiskCommands.CredentialEnvName, "p:"))
        a.Add("force")
        Return a
    End Function

    Public Shared Function Image(target As String, dest As String) As List(Of String)
        Return New List(Of String) From {"vd", "image", target, "to", dest}
    End Function

    Public Shared Function Destroy(name As String, wipe As Boolean) As List(Of String)
        Dim a As New List(Of String) From {"vd", "destroy", name}
        If wipe Then a.Add("wipe")
        a.Add("force")
        Return a
    End Function

    Public Shared Function Adopt(partGuid As String, name As String) As List(Of String)
        Return New List(Of String) From {"vd", "adopt", "fdpart:{" & NormGuid(partGuid) & "}", "as", name}
    End Function

    Public Shared Function Neighbour(d As VdDiskInfo, f As VdExtentInfo, before As Boolean, dict As Dictionary(Of String, String)) As String
        Dim best As VdPartInfo = Nothing
        For Each p In d.Partitions
            If before Then
                If p.Offset + p.Length <= f.Offset AndAlso (best Is Nothing OrElse p.Offset > best.Offset) Then best = p
            Else
                If p.Offset >= f.Offset + f.Length AndAlso (best Is Nothing OrElse p.Offset < best.Offset) Then best = p
            End If
        Next
        If best Is Nothing Then Return T(dict, If(before, "vd_part_edge_start", "vd_part_edge_end"))
        Return PartWord(best, dict)
    End Function

    Public Shared Function PartWord(p As VdPartInfo, dict As Dictionary(Of String, String)) As String
        If p.Letters.Count > 0 Then Return String.Join(" ", p.Letters.ToArray())
        If p.FileDO AndAlso p.Registered <> "" Then Return p.Registered
        Return T(dict, KindKey(p.Kind, p.FileDO))
    End Function

    Public Shared Function PlaceText(d As VdDiskInfo, p As VdPartInfo, dict As Dictionary(Of String, String)) As String
        Return Localization.Format(T(dict, "vd_part_place_fmt"), ModelOf(d, dict), DiskStates.SizeText(p.Length), OffsetText(p.Offset))
    End Function

    Public Shared Function DetailText(d As VdDiskInfo, p As VdPartInfo, dict As Dictionary(Of String, String)) As String
        Return Localization.Format(T(dict, "vd_part_detail_fmt"), d.Number, ModelOf(d, dict), DiskStates.SizeText(p.Length), OffsetText(p.Offset))
    End Function

    Public Shared Function ModelOf(d As VdDiskInfo, dict As Dictionary(Of String, String)) As String
        Return If(d.Model <> "", d.Model, Localization.Format(T(dict, "vd_part_disk_unnamed_fmt"), d.Number))
    End Function

    Public Shared Sub Join(doc As VdDisksDoc, rows As IEnumerable(Of DiskRecord), dict As Dictionary(Of String, String))
        For Each r In rows
            If Not r.IsPartition Then Continue For
            Dim d As VdDiskInfo = Nothing
            Dim p As VdPartInfo = Nothing
            Dim guid = r.Locator
            If guid.StartsWith("fdpart:", StringComparison.OrdinalIgnoreCase) Then guid = guid.Substring(7)
            If doc IsNot Nothing AndAlso doc.FindPartition(guid, d, p) Then
                r.PartitionPlace = PlaceText(d, p, dict)
                r.PartitionDetail = DetailText(d, p, dict)
            Else
                r.PartitionPlace = T(dict, If(doc Is Nothing, "vd_part_place_unread", "vd_part_place_unlisted"))
                r.PartitionDetail = ""
            End If
        Next
    End Sub

    Public Shared Function Read(ByRef problem As String) As VdDisksDoc
        problem = ""
        If Not DiskStateProbe.Enabled Then
            problem = "vd_part_read_failed"
            Return Nothing
        End If
        Try
            Dim psi = CliRunner.NewStartInfo(CliRunner.LocateCLI(), ArgQuoting.JoinArgs(DisksArguments), CliRunner.GetAppDataDir(), False)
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
                    problem = "vd_part_read_failed"
                    Return Nothing
                End If
                p.WaitForExit()
                Dim text As String
                SyncLock gate
                    text = sb.ToString()
                End SyncLock
                If p.ExitCode <> 0 Then
                    ShellLog.Info("vd disks json ended with " & p.ExitCode.ToString(CultureInfo.InvariantCulture))
                    problem = "vd_part_read_failed"
                    Return Nothing
                End If
                Return VdDisksDoc.Parse(text, problem)
            End Using
        Catch ex As Exception
            ShellLog.Write("list the disks", ex)
            problem = "vd_part_read_failed"
            Return Nothing
        End Try
    End Function

    Public Shared Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return Localization.T(key)
    End Function

    Public Shared Function AllKeys() As List(Of String)
        Dim keys As New List(Of String) From {
            "vd_mgr_col_carrier", "vd_part_carrier_file", "vd_part_carrier_partition", "vd_part_new_choice_title",
            "vd_part_new_choice_text", "vd_part_new_choice_store_text", "vd_part_btn_file", "vd_part_btn_partition", "vd_part_store",
            "vd_part_read_failed", "vd_part_title", "vd_part_intro", "vd_part_no_disks", "vd_part_no_usable", "vd_part_disk_fmt",
            "vd_part_disk_unnamed_fmt", "vd_part_disk_refused_fmt", "vd_part_disk_warning_vhd", "vd_part_map_name_fmt",
            "vd_part_seg_free_fmt", "vd_part_seg_unusable_fmt", "vd_part_seg_part_fmt", "vd_part_edge_start", "vd_part_edge_end",
            "vd_part_selected_fmt", "vd_part_none_selected", "vd_part_lbl_size", "vd_part_unit_gib", "vd_part_unit_mib",
            "vd_part_size_max", "vd_part_lbl_profile", "vd_part_profile_fast", "vd_part_profile_plain", "vd_part_profile_vault",
            "vd_part_residue", "vd_part_fast_note", "vd_part_lbl_label", "vd_part_lbl_name", "vd_part_need_extent", "vd_part_need_size",
            "vd_part_too_small", "vd_part_too_big_fmt", "vd_part_bad_label", "vd_part_btn_create", "vd_part_facts", "vd_part_confirm_title",
            "vd_part_confirm_fmt", "vd_part_btn_create_go", "vd_part_place_fmt", "vd_part_place_unread", "vd_part_place_unlisted",
            "vd_part_detail_fmt", "vd_part_detail_locator_fmt", "vd_part_detail_consent", "vd_part_detail_refusals", "vd_part_state_missing",
            "vd_part_state_different", "vd_part_why_missing", "vd_part_why_different", "vd_part_detail_missing", "vd_part_detail_different",
            "vd_part_why_fixed_size", "vd_part_why_job_page", "vd_part_why_no_file", "vd_part_why_adopt", "vd_part_why_not_partition",
            "vd_mgr_act_image", "vd_mgr_act_adopt", "vd_part_image_exists", "vd_part_destroy_title",
            "vd_part_destroy_fmt", "vd_part_destroy_lbl", "vd_part_btn_delete", "vd_part_destroy_wipe", "vd_part_adopt_title",
            "vd_part_adopt_text", "vd_part_adopt_none", "vd_part_adopt_lbl", "vd_part_adopt_item_fmt", "vd_part_btn_adopt",
            "vd_part_reason_other"
        }
        For Each token In ReasonTokens
            keys.Add(ReasonKey(token))
        Next
        keys.AddRange(KindKeys)
        Return keys
    End Function

End Class
