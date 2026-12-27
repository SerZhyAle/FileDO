Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text

' Formats CLI-EVENT-STREAM result.data.numbers for job verdict cards (FILEDO-0779).
' Replaces raw camelCase JSON keys with localized plain-language labels, formats
' byte counts in binary IEC units (B, KiB, MiB, GiB, TiB), orders known metrics
' consistently, and humanizes any unmapped scalar key.
Public Module ResultSummaryFormatter

    Public Enum SummaryUnit
        Plain = 0
        Bytes = 1
        SpeedMBps = 2
        SizeMB = 3
        SizeGB = 4
        Milliseconds = 5
        Seconds = 6
        Percent = 7
    End Enum

    Private NotInheritable Class MetricSpec
        Public ReadOnly JsonKey As String
        Public ReadOnly LocKey As String
        Public ReadOnly Unit As SummaryUnit

        Public Sub New(jsonKey As String, locKey As String, unit As SummaryUnit)
            Me.JsonKey = jsonKey
            Me.LocKey = locKey
            Me.Unit = unit
        End Sub
    End Class

    Private ReadOnly OrderedSpecs As MetricSpec() = {
        New MetricSpec("totalFiles", "res_num_total_files", SummaryUnit.Plain),
        New MetricSpec("totalFolders", "res_num_total_folders", SummaryUnit.Plain),
        New MetricSpec("volumeName", "res_num_volume_name", SummaryUnit.Plain),
        New MetricSpec("fileSystem", "res_num_file_system", SummaryUnit.Plain),
        New MetricSpec("diskModel", "res_num_disk_model", SummaryUnit.Plain),
        New MetricSpec("substTarget", "res_num_subst_target", SummaryUnit.Plain),
        New MetricSpec("totalBytes", "res_num_total_bytes", SummaryUnit.Bytes),
        New MetricSpec("freeBytes", "res_num_free_bytes", SummaryUnit.Bytes),
        New MetricSpec("availableBytes", "res_num_available_bytes", SummaryUnit.Bytes),
        New MetricSpec("usagePercent", "res_num_usage_percent", SummaryUnit.Percent),
        New MetricSpec("sizeBytes", "res_num_size_bytes", SummaryUnit.Bytes),
        New MetricSpec("fileCount", "res_num_file_count", SummaryUnit.Plain),
        New MetricSpec("folderCount", "res_num_folder_count", SummaryUnit.Plain),
        New MetricSpec("checkedFiles", "res_num_checked_files", SummaryUnit.Plain),
        New MetricSpec("damagedFiles", "res_num_damaged_files", SummaryUnit.Plain),
        New MetricSpec("newlyDamagedFiles", "res_num_newly_damaged_files", SummaryUnit.Plain),
        New MetricSpec("knownDamagedFiles", "res_num_known_damaged_files", SummaryUnit.Plain),
        New MetricSpec("unverifiedFiles", "res_num_unverified_files", SummaryUnit.Plain),
        New MetricSpec("onlineOnlyFiles", "res_num_online_only_files", SummaryUnit.Plain),
        New MetricSpec("onlineOnlyRead", "res_num_online_only_read", SummaryUnit.Plain),
        New MetricSpec("skippedGoodFiles", "res_num_skipped_good_files", SummaryUnit.Plain),
        New MetricSpec("subfolderCount", "res_num_subfolder_count", SummaryUnit.Plain),
        New MetricSpec("shownFolders", "res_num_shown_folders", SummaryUnit.Plain),
        New MetricSpec("rootFilesCount", "res_num_root_files_count", SummaryUnit.Plain),
        New MetricSpec("rootFilesBytes", "res_num_root_files_bytes", SummaryUnit.Bytes),
        New MetricSpec("scannedFiles", "res_num_scanned_files", SummaryUnit.Plain),
        New MetricSpec("filesScanned", "res_num_scanned_files", SummaryUnit.Plain),
        New MetricSpec("searchedFiles", "res_num_searched_files", SummaryUnit.Plain),
        New MetricSpec("scannedBytes", "res_num_scanned_bytes", SummaryUnit.Bytes),
        New MetricSpec("scannedFolders", "res_num_scanned_folders", SummaryUnit.Plain),
        New MetricSpec("matchedFiles", "res_num_matched_files", SummaryUnit.Plain),
        New MetricSpec("matchCount", "res_num_match_count", SummaryUnit.Plain),
        New MetricSpec("matchedBytes", "res_num_matched_bytes", SummaryUnit.Bytes),
        New MetricSpec("shownFiles", "res_num_shown_files", SummaryUnit.Plain),
        New MetricSpec("skippedBinary", "res_num_skipped_binary", SummaryUnit.Plain),
        New MetricSpec("skippedEncoding", "res_num_skipped_encoding", SummaryUnit.Plain),
        New MetricSpec("skippedTooLarge", "res_num_skipped_too_large", SummaryUnit.Plain),
        New MetricSpec("textFiles", "res_num_text_files", SummaryUnit.Plain),
        New MetricSpec("binaryFiles", "res_num_binary_files", SummaryUnit.Plain),
        New MetricSpec("issueFiles", "res_num_issue_files", SummaryUnit.Plain),
        New MetricSpec("mixedFiles", "res_num_mixed_files", SummaryUnit.Plain),
        New MetricSpec("brokenFiles", "res_num_broken_files", SummaryUnit.Plain),
        New MetricSpec("crlfFiles", "res_num_crlf_files", SummaryUnit.Plain),
        New MetricSpec("lfFiles", "res_num_lf_files", SummaryUnit.Plain),
        New MetricSpec("crFiles", "res_num_cr_files", SummaryUnit.Plain),
        New MetricSpec("noneEolFiles", "res_num_none_eol_files", SummaryUnit.Plain),
        New MetricSpec("bomFiles", "res_num_bom_files", SummaryUnit.Plain),
        New MetricSpec("hashedFiles", "res_num_hashed_files", SummaryUnit.Plain),
        New MetricSpec("hashedBytes", "res_num_hashed_bytes", SummaryUnit.Bytes),
        New MetricSpec("differedFiles", "res_num_differed_files", SummaryUnit.Plain),
        New MetricSpec("missingFiles", "res_num_missing_files", SummaryUnit.Plain),
        New MetricSpec("newFiles", "res_num_new_files", SummaryUnit.Plain),
        New MetricSpec("unreadableFiles", "res_num_unreadable_files", SummaryUnit.Plain),
        New MetricSpec("unreadableEntries", "res_num_unreadable_entries", SummaryUnit.Plain),
        New MetricSpec("unreadableCount", "res_num_unreadable_count", SummaryUnit.Plain),
        New MetricSpec("unreadable", "res_num_unreadable", SummaryUnit.Plain),
        New MetricSpec("uploadMBps", "res_num_upload_mbps", SummaryUnit.SpeedMBps),
        New MetricSpec("downloadMBps", "res_num_download_mbps", SummaryUnit.SpeedMBps),
        New MetricSpec("uploadMs", "res_num_upload_ms", SummaryUnit.Milliseconds),
        New MetricSpec("downloadMs", "res_num_download_ms", SummaryUnit.Milliseconds),
        New MetricSpec("fileSizeMB", "res_num_file_size_mb", SummaryUnit.SizeMB),
        New MetricSpec("averageSpeedMBps", "res_num_average_speed_mbps", SummaryUnit.SpeedMBps),
        New MetricSpec("baselineSpeedMBps", "res_num_baseline_speed_mbps", SummaryUnit.SpeedMBps),
        New MetricSpec("estimatedRealCapacityGB", "res_num_estimated_real_capacity_gb", SummaryUnit.SizeGB),
        New MetricSpec("uncoveredGB", "res_num_uncovered_gb", SummaryUnit.SizeGB),
        New MetricSpec("filesWritten", "res_num_files_written", SummaryUnit.Plain),
        New MetricSpec("bytesWritten", "res_num_bytes_written", SummaryUnit.Bytes),
        New MetricSpec("speedAnomalies", "res_num_speed_anomalies", SummaryUnit.Plain),
        New MetricSpec("cachedReads", "res_num_cached_reads", SummaryUnit.Plain),
        New MetricSpec("filesCreated", "res_num_files_created", SummaryUnit.Plain),
        New MetricSpec("filesChecked", "res_num_files_checked", SummaryUnit.Plain),
        New MetricSpec("filesDeleted", "res_num_files_deleted", SummaryUnit.Plain),
        New MetricSpec("filesNotDeleted", "res_num_files_not_deleted", SummaryUnit.Plain),
        New MetricSpec("headersOK", "res_num_headers_ok", SummaryUnit.Plain),
        New MetricSpec("headersWrong", "res_num_headers_wrong", SummaryUnit.Plain),
        New MetricSpec("notFileDO", "res_num_not_filedo", SummaryUnit.Plain),
        New MetricSpec("oldFormatFiles", "res_num_old_format_files", SummaryUnit.Plain),
        New MetricSpec("duplicateGroups", "res_num_duplicate_groups", SummaryUnit.Plain),
        New MetricSpec("duplicateFiles", "res_num_duplicate_files", SummaryUnit.Plain),
        New MetricSpec("duplicateBytes", "res_num_duplicate_bytes", SummaryUnit.Bytes),
        New MetricSpec("keptOriginals", "res_num_kept_originals", SummaryUnit.Plain),
        New MetricSpec("archivedFiles", "res_num_archived_files", SummaryUnit.Plain),
        New MetricSpec("archivedBytes", "res_num_archived_bytes", SummaryUnit.Bytes),
        New MetricSpec("emptyDirsRemoved", "res_num_empty_dirs_removed", SummaryUnit.Plain),
        New MetricSpec("minFileSizeBytes", "res_num_min_file_size_bytes", SummaryUnit.Bytes),
        New MetricSpec("staleSkipped", "res_num_stale_skipped", SummaryUnit.Plain),
        New MetricSpec("deleted", "res_num_deleted", SummaryUnit.Plain),
        New MetricSpec("moved", "res_num_moved", SummaryUnit.Plain),
        New MetricSpec("skipped", "res_num_skipped", SummaryUnit.Plain),
        New MetricSpec("failed", "res_num_failed", SummaryUnit.Plain),
        New MetricSpec("refused", "res_num_refused", SummaryUnit.Plain),
        New MetricSpec("totalSource", "res_num_total_source", SummaryUnit.Plain),
        New MetricSpec("totalTarget", "res_num_total_target", SummaryUnit.Plain),
        New MetricSpec("sameFiles", "res_num_same_files", SummaryUnit.Plain),
        New MetricSpec("differentFiles", "res_num_different_files", SummaryUnit.Plain),
        New MetricSpec("onlyInSource", "res_num_only_in_source", SummaryUnit.Plain),
        New MetricSpec("onlyInTarget", "res_num_only_in_target", SummaryUnit.Plain),
        New MetricSpec("copiedFiles", "res_num_copied_files", SummaryUnit.Plain),
        New MetricSpec("copiedBytes", "res_num_copied_bytes", SummaryUnit.Bytes),
        New MetricSpec("movedFiles", "res_num_moved_files", SummaryUnit.Plain),
        New MetricSpec("movedBytes", "res_num_moved_bytes", SummaryUnit.Bytes),
        New MetricSpec("deletedFiles", "res_num_deleted_files", SummaryUnit.Plain),
        New MetricSpec("deletedBytes", "res_num_deleted_bytes", SummaryUnit.Bytes),
        New MetricSpec("alreadyThereFiles", "res_num_already_there_files", SummaryUnit.Plain),
        New MetricSpec("replacedFiles", "res_num_replaced_files", SummaryUnit.Plain),
        New MetricSpec("renamedFiles", "res_num_renamed_files", SummaryUnit.Plain),
        New MetricSpec("keptFiles", "res_num_kept_files", SummaryUnit.Plain),
        New MetricSpec("skippedFiles", "res_num_skipped_files", SummaryUnit.Plain),
        New MetricSpec("skippedOlderFiles", "res_num_skipped_older_files", SummaryUnit.Plain),
        New MetricSpec("skippedTieFiles", "res_num_skipped_tie_files", SummaryUnit.Plain),
        New MetricSpec("resumedFiles", "res_num_resumed_files", SummaryUnit.Plain),
        New MetricSpec("conflicts", "res_num_conflicts", SummaryUnit.Plain),
        New MetricSpec("excludedEntries", "res_num_excluded_entries", SummaryUnit.Plain),
        New MetricSpec("excludedDirs", "res_num_excluded_dirs", SummaryUnit.Plain),
        New MetricSpec("excludedFiles", "res_num_excluded_files", SummaryUnit.Plain),
        New MetricSpec("items", "res_num_items", SummaryUnit.Plain),
        New MetricSpec("itemsCopied", "res_num_items_copied", SummaryUnit.Plain),
        New MetricSpec("itemsFailed", "res_num_items_failed", SummaryUnit.Plain),
        New MetricSpec("itemsMissing", "res_num_items_missing", SummaryUnit.Plain),
        New MetricSpec("itemsRefused", "res_num_items_refused", SummaryUnit.Plain),
        New MetricSpec("itemsResumed", "res_num_items_resumed", SummaryUnit.Plain),
        New MetricSpec("wipedFiles", "res_num_wiped_files", SummaryUnit.Plain),
        New MetricSpec("wipedBytes", "res_num_wiped_bytes", SummaryUnit.Bytes),
        New MetricSpec("wipedTargets", "res_num_wiped_targets", SummaryUnit.Plain),
        New MetricSpec("targets", "res_num_targets", SummaryUnit.Plain),
        New MetricSpec("failedTargets", "res_num_failed_targets", SummaryUnit.Plain),
        New MetricSpec("totalEntries", "res_num_total_entries", SummaryUnit.Plain),
        New MetricSpec("deletedEntries", "res_num_deleted_entries", SummaryUnit.Plain),
        New MetricSpec("failedEntries", "res_num_failed_entries", SummaryUnit.Plain),
        New MetricSpec("remainingEntries", "res_num_remaining_entries", SummaryUnit.Plain),
        New MetricSpec("topLevelEntries", "res_num_top_level_entries", SummaryUnit.Plain),
        New MetricSpec("remainingFiles", "res_num_remaining_files", SummaryUnit.Plain),
        New MetricSpec("files", "res_num_files", SummaryUnit.Plain),
        New MetricSpec("folders", "res_num_folders", SummaryUnit.Plain),
        New MetricSpec("entries", "res_num_entries", SummaryUnit.Plain),
        New MetricSpec("bytes", "res_num_bytes", SummaryUnit.Bytes),
        New MetricSpec("archiveBytes", "res_num_archive_bytes", SummaryUnit.Bytes),
        New MetricSpec("freedBytes", "res_num_freed_bytes", SummaryUnit.Bytes),
        New MetricSpec("level", "res_num_level", SummaryUnit.Plain),
        New MetricSpec("probeSeconds", "res_num_probe_seconds", SummaryUnit.Seconds),
        New MetricSpec("skippedLinks", "res_num_skipped_links", SummaryUnit.Plain),
        New MetricSpec("skippedSystem", "res_num_skipped_system", SummaryUnit.Plain),
        New MetricSpec("generation", "res_num_generation", SummaryUnit.Plain),
        New MetricSpec("retiredGeneration", "res_num_retired_generation", SummaryUnit.Plain),
        New MetricSpec("keepCount", "res_num_keep_count", SummaryUnit.Plain),
        New MetricSpec("keepDays", "res_num_keep_days", SummaryUnit.Plain),
        New MetricSpec("keptCount", "res_num_kept_count", SummaryUnit.Plain),
        New MetricSpec("retiredCount", "res_num_retired_count", SummaryUnit.Plain),
        New MetricSpec("monthlyKept", "res_num_monthly_kept", SummaryUnit.Plain),
        New MetricSpec("leftOutFiles", "res_num_left_out_files", SummaryUnit.Plain),
        New MetricSpec("packed", "res_num_packed", SummaryUnit.Plain),
        New MetricSpec("containerBytes", "res_num_container_bytes", SummaryUnit.Bytes),
        New MetricSpec("sourceBytes", "res_num_source_bytes", SummaryUnit.Bytes),
        New MetricSpec("restoredBytes", "res_num_restored_bytes", SummaryUnit.Bytes),
        New MetricSpec("revealedBytes", "res_num_revealed_bytes", SummaryUnit.Bytes),
        New MetricSpec("payloadBytes", "res_num_payload_bytes", SummaryUnit.Bytes),
        New MetricSpec("treeBytes", "res_num_tree_bytes", SummaryUnit.Bytes),
        New MetricSpec("treeEntries", "res_num_tree_entries", SummaryUnit.Plain),
        New MetricSpec("chunks", "res_num_chunks", SummaryUnit.Plain),
        New MetricSpec("chunksVerified", "res_num_chunks_verified", SummaryUnit.Plain),
        New MetricSpec("suite", "res_num_suite", SummaryUnit.Plain),
        New MetricSpec("formatVersion", "res_num_format_version", SummaryUnit.Plain),
        New MetricSpec("disks", "res_num_disks", SummaryUnit.Plain),
        New MetricSpec("count", "res_num_count", SummaryUnit.Plain),
        New MetricSpec("mounted", "res_num_mounted", SummaryUnit.Plain),
        New MetricSpec("logicalBytes", "res_num_logical_bytes", SummaryUnit.Bytes),
        New MetricSpec("fileBytes", "res_num_file_bytes", SummaryUnit.Bytes),
        New MetricSpec("clusterCount", "res_num_cluster_count", SummaryUnit.Plain),
        New MetricSpec("clustersAllocated", "res_num_clusters_allocated", SummaryUnit.Plain),
        New MetricSpec("resumedClusters", "res_num_resumed_clusters", SummaryUnit.Plain),
        New MetricSpec("mountCount", "res_num_mount_count", SummaryUnit.Plain),
        New MetricSpec("plannedFiles", "res_num_planned_files", SummaryUnit.Plain),
        New MetricSpec("plannedBytes", "res_num_planned_bytes", SummaryUnit.Bytes),
        New MetricSpec("plannedTransferBytes", "res_num_planned_transfer_bytes", SummaryUnit.Bytes),
        New MetricSpec("plannedFreeBytes", "res_num_planned_free_bytes", SummaryUnit.Bytes),
        New MetricSpec("plannedDeleteFiles", "res_num_planned_delete_files", SummaryUnit.Plain),
        New MetricSpec("runId", "res_num_run_id", SummaryUnit.Plain)
    }

    Public Function FormatLines(numbers As Dictionary(Of String, Object),
                                Optional dict As Dictionary(Of String, String) = Nothing) As List(Of String)
        Dim lines As New List(Of String)()
        If numbers Is Nothing OrElse numbers.Count = 0 Then Return lines

        Dim activeDict = If(dict, Localization.GetDict(ShellSettings.Language()))
        Dim emitted As New HashSet(Of String)(StringComparer.Ordinal)

        For Each spec In OrderedSpecs
            Dim raw As Object = Nothing
            If Not numbers.TryGetValue(spec.JsonKey, raw) Then Continue For
            If Not IsScalarValue(raw) Then Continue For
            emitted.Add(spec.JsonKey)
            Dim label = LookupLabel(activeDict, spec.LocKey, spec.JsonKey)
            lines.Add(label & ": " & FormatValue(raw, spec.Unit))
        Next

        Dim extras As New List(Of String)()
        For Each k In numbers.Keys
            If Not emitted.Contains(k) Then extras.Add(k)
        Next
        extras.Sort(StringComparer.Ordinal)

        For Each k In extras
            Dim raw = numbers(k)
            If Not IsScalarValue(raw) Then Continue For
            Dim label = HumanizeKey(k)
            Dim unit = InferUnit(k)
            lines.Add(label & ": " & FormatValue(raw, unit))
        Next

        Return lines
    End Function

    Public Function FormatBytes(bytes As Long) As String
        If bytes = 0L Then Return "0 B"
        Dim negative = bytes < 0L
        Dim magnitude As Double = If(bytes = Long.MinValue, 9223372036854775808.0, Math.Abs(CDbl(bytes)))
        Dim prefix = If(negative, "-", "")
        Const KiB As Double = 1024.0
        Const MiB As Double = KiB * 1024.0
        Const GiB As Double = MiB * 1024.0
        Const TiB As Double = GiB * 1024.0
        If magnitude >= TiB Then Return prefix & (magnitude / TiB).ToString("0.00", CultureInfo.InvariantCulture) & " TiB"
        If magnitude >= GiB Then Return prefix & (magnitude / GiB).ToString("0.00", CultureInfo.InvariantCulture) & " GiB"
        If magnitude >= MiB Then Return prefix & (magnitude / MiB).ToString("0.00", CultureInfo.InvariantCulture) & " MiB"
        If magnitude >= KiB Then Return prefix & (magnitude / KiB).ToString("0.00", CultureInfo.InvariantCulture) & " KiB"
        Return prefix & CLng(Math.Truncate(magnitude)).ToString(CultureInfo.InvariantCulture) & " B"
    End Function

    Public Function HumanizeKey(key As String) As String
        If String.IsNullOrWhiteSpace(key) Then Return ""
        Dim words As New List(Of String)()
        Dim current As New StringBuilder()
        For i = 0 To key.Length - 1
            Dim ch = key(i)
            If ch = "_"c OrElse ch = "-"c OrElse Char.IsWhiteSpace(ch) Then
                If current.Length > 0 Then
                    words.Add(current.ToString())
                    current.Clear()
                End If
                Continue For
            End If
            If current.Length > 0 AndAlso Char.IsUpper(ch) Then
                Dim prev = key(i - 1)
                Dim nextLower = (i + 1 < key.Length) AndAlso Char.IsLower(key(i + 1))
                If Char.IsLower(prev) OrElse Char.IsDigit(prev) OrElse (Char.IsUpper(prev) AndAlso nextLower) Then
                    words.Add(current.ToString())
                    current.Clear()
                End If
            End If
            current.Append(ch)
        Next
        If current.Length > 0 Then words.Add(current.ToString())
        If words.Count = 0 Then Return key

        For i = 0 To words.Count - 1
            Dim w = words(i)
            If IsPreservedToken(w) Then
                words(i) = w
            ElseIf i = 0 Then
                words(i) = Char.ToUpperInvariant(w(0)) & w.Substring(1).ToLowerInvariant()
            Else
                words(i) = w.ToLowerInvariant()
            End If
        Next
        Return String.Join(" ", words)
    End Function

    Private Function IsPreservedToken(word As String) As Boolean
        Select Case word
            Case "ID", "MB", "GB", "KB", "KiB", "MiB", "GiB", "MBps", "OK", "FileDO"
                Return True
            Case Else
                Return False
        End Select
    End Function

    Private Function LookupLabel(dict As Dictionary(Of String, String), locKey As String, fallbackKey As String) As String
        Dim translated As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(locKey, translated) AndAlso Not String.IsNullOrWhiteSpace(translated) Then
            Return translated
        End If
        Return HumanizeKey(fallbackKey)
    End Function

    Private Function IsScalarValue(value As Object) As Boolean
        If value Is Nothing Then Return False
        If TypeOf value Is String Then Return Not String.IsNullOrWhiteSpace(DirectCast(value, String))
        If TypeOf value Is System.Collections.IDictionary Then Return False
        If TypeOf value Is System.Collections.IEnumerable Then Return False
        Return True
    End Function

    Private Function InferUnit(key As String) As SummaryUnit
        If String.Equals(key, "bytes", StringComparison.OrdinalIgnoreCase) OrElse
           key.EndsWith("Bytes", StringComparison.Ordinal) OrElse
           key.EndsWith("_bytes", StringComparison.OrdinalIgnoreCase) Then
            Return SummaryUnit.Bytes
        End If
        If key.EndsWith("MBps", StringComparison.Ordinal) Then Return SummaryUnit.SpeedMBps
        If key.EndsWith("Ms", StringComparison.Ordinal) Then Return SummaryUnit.Milliseconds
        If key.EndsWith("GB", StringComparison.Ordinal) Then Return SummaryUnit.SizeGB
        If key.EndsWith("MB", StringComparison.Ordinal) Then Return SummaryUnit.SizeMB
        Return SummaryUnit.Plain
    End Function

    Private Function FormatValue(value As Object, unit As SummaryUnit) As String
        Select Case unit
            Case SummaryUnit.Bytes
                Dim n As Long
                If TryToLong(value, n) Then Return FormatBytes(n)
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    Return FormatBytes(CLng(Math.Round(d)))
                End If
            Case SummaryUnit.SpeedMBps
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    Return d.ToString("0.00", CultureInfo.InvariantCulture) & " MB/s"
                End If
            Case SummaryUnit.SizeGB
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    Return d.ToString("0.00", CultureInfo.InvariantCulture) & " GB"
                End If
            Case SummaryUnit.SizeMB
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    If Math.Abs(d - Math.Round(d)) < 0.005 Then
                        Return Math.Round(d).ToString("0", CultureInfo.InvariantCulture) & " MB"
                    End If
                    Return d.ToString("0.00", CultureInfo.InvariantCulture) & " MB"
                End If
            Case SummaryUnit.Milliseconds
                Dim n As Long
                If TryToLong(value, n) Then Return n.ToString(CultureInfo.InvariantCulture) & " ms"
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    Return Math.Round(d).ToString("0", CultureInfo.InvariantCulture) & " ms"
                End If
            Case SummaryUnit.Seconds
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    Return d.ToString("0.0", CultureInfo.InvariantCulture) & " s"
                End If
            Case SummaryUnit.Percent
                Dim d As Double
                If TryToDouble(value, d) AndAlso Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                    Return d.ToString("0.0", CultureInfo.InvariantCulture) & "%"
                End If
        End Select

        If unit = SummaryUnit.Plain AndAlso TypeOf value Is String Then
            Return DirectCast(value, String)
        End If
        Dim whole As Long
        If TryToLong(value, whole) Then Return whole.ToString(CultureInfo.InvariantCulture)
        Dim dbl As Double
        If (TypeOf value Is Double OrElse TypeOf value Is Single OrElse TypeOf value Is Decimal) AndAlso TryToDouble(value, dbl) Then
            Return dbl.ToString("0.##", CultureInfo.InvariantCulture)
        End If
        Return value.ToString()
    End Function

    Private Function TryToLong(value As Object, ByRef result As Long) As Boolean
        If TypeOf value Is Long Then
            result = DirectCast(value, Long)
            Return True
        End If
        If TypeOf value Is Integer Then
            result = DirectCast(value, Integer)
            Return True
        End If
        If TypeOf value Is Short Then
            result = DirectCast(value, Short)
            Return True
        End If
        If TypeOf value Is Byte Then
            result = DirectCast(value, Byte)
            Return True
        End If
        If TypeOf value Is UInteger Then
            result = CLng(DirectCast(value, UInteger))
            Return True
        End If
        If TypeOf value Is ULong Then
            Dim u = DirectCast(value, ULong)
            If u <= CULng(Long.MaxValue) Then
                result = CLng(u)
                Return True
            End If
            Return False
        End If
        If TypeOf value Is String Then
            Return Long.TryParse(DirectCast(value, String), NumberStyles.Integer, CultureInfo.InvariantCulture, result)
        End If
        Return False
    End Function

    Private Function TryToDouble(value As Object, ByRef result As Double) As Boolean
        If TypeOf value Is Double Then
            result = DirectCast(value, Double)
            Return True
        End If
        If TypeOf value Is Single Then
            result = CDbl(DirectCast(value, Single))
            Return True
        End If
        If TypeOf value Is Decimal Then
            result = CDbl(DirectCast(value, Decimal))
            Return True
        End If
        Dim n As Long
        If TryToLong(value, n) Then
            result = CDbl(n)
            Return True
        End If
        If TypeOf value Is String Then
            Return Double.TryParse(DirectCast(value, String), NumberStyles.Float, CultureInfo.InvariantCulture, result)
        End If
        Return False
    End Function

End Module

Public NotInheritable Class CompareReportItem
    Public Property RelPath As String = ""
    Public Property Detail As String = ""
End Class

' Bounded parser for `compare_report_*.log` written by `cmd/filedo/compare.go` (FILEDO-0840).
' Reads modified/different-size, only-in-source, and only-in-target sections line by line,
' capping retained items per section while counting full totals.
Public NotInheritable Class CompareReportSummary
    Public Const MaxPerSection As Integer = 50

    Public Property Different As List(Of CompareReportItem) = New List(Of CompareReportItem)()
    Public Property OnlySource As List(Of CompareReportItem) = New List(Of CompareReportItem)()
    Public Property OnlyTarget As List(Of CompareReportItem) = New List(Of CompareReportItem)()
    Public Property TotalDifferent As Integer = 0
    Public Property TotalOnlySource As Integer = 0
    Public Property TotalOnlyTarget As Integer = 0

    Public ReadOnly Property TotalCount As Integer
        Get
            Return TotalDifferent + TotalOnlySource + TotalOnlyTarget
        End Get
    End Property

    Public ReadOnly Property ShownCount As Integer
        Get
            Return Different.Count + OnlySource.Count + OnlyTarget.Count
        End Get
    End Property

    Public Shared Function LoadFromFile(path As String) As CompareReportSummary
        If String.IsNullOrWhiteSpace(path) OrElse Not File.Exists(path) Then Return Nothing
        Try
            Using reader As New StreamReader(path, New UTF8Encoding(False))
                Return ParseReader(reader)
            End Using
        Catch ex As Exception
            ShellLog.Write("read compare report " & path, ex)
            Return Nothing
        End Try
    End Function

    Public Shared Function ParseText(text As String) As CompareReportSummary
        If String.IsNullOrWhiteSpace(text) Then Return New CompareReportSummary()
        Using reader As New StringReader(text)
            Return ParseReader(reader)
        End Using
    End Function

    Private Shared Function ParseReader(reader As TextReader) As CompareReportSummary
        Dim summary As New CompareReportSummary()
        Dim section As Integer = 0 ' 0=none, 1=different, 2=onlySource, 3=onlyTarget
        Dim rawLine = reader.ReadLine()
        While rawLine IsNot Nothing
            Dim line = rawLine.Trim()
            If line = "" Then
                section = 0
            ElseIf String.Equals(line, "Files present on both sides with different sizes:", StringComparison.OrdinalIgnoreCase) OrElse
                   String.Equals(line, "Files present on both sides with different content:", StringComparison.OrdinalIgnoreCase) Then
                section = 1
            ElseIf String.Equals(line, "Only in source:", StringComparison.OrdinalIgnoreCase) Then
                section = 2
            ElseIf String.Equals(line, "Only in target:", StringComparison.OrdinalIgnoreCase) Then
                section = 3
            ElseIf section > 0 Then
                Dim item = ParseEntryLine(line)
                If item IsNot Nothing Then
                    Select Case section
                        Case 1
                            summary.TotalDifferent += 1
                            If summary.Different.Count < MaxPerSection Then summary.Different.Add(item)
                        Case 2
                            summary.TotalOnlySource += 1
                            If summary.OnlySource.Count < MaxPerSection Then summary.OnlySource.Add(item)
                        Case 3
                            summary.TotalOnlyTarget += 1
                            If summary.OnlyTarget.Count < MaxPerSection Then summary.OnlyTarget.Add(item)
                    End Select
                End If
            End If
            rawLine = reader.ReadLine()
        End While
        Return summary
    End Function

    Private Shared Function ParseEntryLine(line As String) As CompareReportItem
        If String.IsNullOrWhiteSpace(line) Then Return Nothing
        Dim sep = line.IndexOf(" | ", StringComparison.Ordinal)
        If sep < 0 Then
            Return New CompareReportItem With {.RelPath = line.Trim(), .Detail = ""}
        End If
        Dim rel = line.Substring(0, sep).Trim()
        If rel = "" Then Return Nothing
        Dim detail = line.Substring(sep + 3).Trim()
        Return New CompareReportItem With {.RelPath = rel, .Detail = detail}
    End Function
End Class
