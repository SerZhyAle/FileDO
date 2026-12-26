' The Job Catalogue (SP-0006 section 12 / R2).
' Encapsulates the job definitions, parameter rules, and consequences for the UI Shell.
Public Class JobDefinition
    Public Property Id As String
    Public Property GroupKey As String
    Public Property LabelKey As String
    Public Property PurposeKey As String
    Public Property TargetKind As TargetType ' Drive, Folder, File, SourceAndTarget, None
    Public Property IsDestructive As Boolean = False
    Public Property NeedsElevation As Boolean = False
    Public Property DefaultVerb As String
    Public Property Reversibility As String ' reversible, partly reversible, permanent

    Public Enum TargetType
        Drive
        Folder
        File
        SourceAndTarget
        None
    End Enum
End Class

Public Module JobCatalogue

    Private ReadOnly jobs As New Dictionary(Of String, JobDefinition)()

    Sub New()
        ' Check group
        Register(New JobDefinition With {
            .Id = "rail_job_capacity",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_capacity",
            .PurposeKey = "purpose_job_capacity",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "test",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_speed",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_speed",
            .PurposeKey = "purpose_job_speed",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "speed",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_checkup",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_checkup",
            .PurposeKey = "purpose_job_checkup",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "checkup",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_info",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_info",
            .PurposeKey = "purpose_job_info",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "info",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_inspect",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_inspect",
            .PurposeKey = "purpose_job_inspect",
            .TargetKind = JobDefinition.TargetType.Folder,
            .DefaultVerb = "list",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_damaged",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_damaged",
            .PurposeKey = "purpose_job_damaged",
            .TargetKind = JobDefinition.TargetType.Folder,
            .DefaultVerb = "check",
            .Reversibility = "reversible"
        })

        ' Probe and recover are the raw-I/O pair of the CLI (command_handlers.go): probe writes
        ' straight to the volume and can leave it unreadable, and recover is what puts it back.
        ' Both need Administrator, and both are destructive - which is why they were not worth
        ' leaving to the expert page alone, where nothing says either of those things.
        Register(New JobDefinition With {
            .Id = "rail_job_probe",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_probe",
            .PurposeKey = "purpose_job_probe",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "probe",
            .IsDestructive = True,
            .NeedsElevation = True,
            .Reversibility = "permanent"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_recover",
            .GroupKey = "rail_group_check",
            .LabelKey = "rail_job_recover",
            .PurposeKey = "purpose_job_recover",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "recover",
            .IsDestructive = True,
            .NeedsElevation = True,
            .Reversibility = "permanent"
        })

        ' Tidy group
        '
        ' Finding duplicates changes nothing, so the job is reversible. Delete and Move are answers
        ' on its page, and the page turns the badge, the accent and a typed word on when one is
        ' chosen (SP-0029 GUI-03), the way the Protect pages do for their dispositions.
        Register(New JobDefinition With {
            .Id = "rail_job_duplicates",
            .GroupKey = "rail_group_tidy",
            .LabelKey = "rail_job_duplicates",
            .PurposeKey = "purpose_job_duplicates",
            .TargetKind = JobDefinition.TargetType.Folder,
            .DefaultVerb = "cd",
            .Reversibility = "reversible"
        })

        ' Comparing changes nothing, so the job is reversible. A delete rule is an answer on its
        ' page, and the page turns the badge, the accent, "permanent" and the typed DELETE on when
        ' one is chosen, the way it does for Duplicates (AUD-16-F1).
        Register(New JobDefinition With {
            .Id = "rail_job_compare",
            .GroupKey = "rail_group_tidy",
            .LabelKey = "rail_job_compare",
            .PurposeKey = "purpose_job_compare",
            .TargetKind = JobDefinition.TargetType.SourceAndTarget,
            .DefaultVerb = "compare",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_clean",
            .GroupKey = "rail_group_tidy",
            .LabelKey = "rail_job_clean",
            .PurposeKey = "purpose_job_clean",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "clean",
            .IsDestructive = True,
            .Reversibility = "permanent"
        })

        ' Move group
        Register(New JobDefinition With {
            .Id = "rail_job_copy",
            .GroupKey = "rail_group_move",
            .LabelKey = "rail_job_copy",
            .PurposeKey = "purpose_job_copy",
            .TargetKind = JobDefinition.TargetType.SourceAndTarget,
            .DefaultVerb = "copy",
            .Reversibility = "reversible"
        })

        ' Erase group
        Register(New JobDefinition With {
            .Id = "rail_job_fill",
            .GroupKey = "rail_group_erase",
            .LabelKey = "rail_job_fill",
            .PurposeKey = "purpose_job_fill",
            .TargetKind = JobDefinition.TargetType.Drive,
            .DefaultVerb = "fill",
            .IsDestructive = True,
            .Reversibility = "partly reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_wipe",
            .GroupKey = "rail_group_erase",
            .LabelKey = "rail_job_wipe",
            .PurposeKey = "purpose_job_wipe",
            .TargetKind = JobDefinition.TargetType.Folder,
            .DefaultVerb = "wipe",
            .IsDestructive = True,
            .Reversibility = "permanent"
        })

        ' Protect group - the secret files of SP-0005, one job per verb.
        '
        ' None of the three is marked destructive, and that is not an
        ' oversight: what each one does by default leaves every byte the user
        ' had. Secure keeps the original (Q9), unsecure writes a new file
        ' beside the container, and a reveal writes a copy and takes it away
        ' again. The destructive shapes are dispositions inside the page -
        ' "delete the original", "overwrite it" - and the page turns the
        ' badge, the accent and the typed confirmation on when one is chosen,
        ' which is the honest place for them: the job is not destructive, the
        ' answer to one of its questions is.
        Register(New JobDefinition With {
            .Id = "rail_job_secure",
            .GroupKey = "rail_group_protect",
            .LabelKey = "rail_job_secure",
            .PurposeKey = "purpose_job_secure",
            .TargetKind = JobDefinition.TargetType.File,
            .DefaultVerb = "secure",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_unsecure",
            .GroupKey = "rail_group_protect",
            .LabelKey = "rail_job_unsecure",
            .PurposeKey = "purpose_job_unsecure",
            .TargetKind = JobDefinition.TargetType.File,
            .DefaultVerb = "unsecure",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_reveal",
            .GroupKey = "rail_group_protect",
            .LabelKey = "rail_job_reveal",
            .PurposeKey = "purpose_job_reveal",
            .TargetKind = JobDefinition.TargetType.File,
            .DefaultVerb = "reveal",
            .Reversibility = "reversible"
        })

        ' The backup pair (SP-0198) - a restorable copy of a folder, a drive or a network folder, in the
        ' Protect group beside the secret files it can be sealed into. Neither is destructive: a backup
        ' only reads its source and writes a new file under a name that is never taken, and a restore
        ' writes a new folder and never merges into or replaces one. Deleting the archive after a
        ' restore is an answer on the page, and the page turns the badge and the accent on for it.
        Register(New JobDefinition With {
            .Id = "rail_job_backup",
            .GroupKey = "rail_group_protect",
            .LabelKey = "rail_job_backup",
            .PurposeKey = "purpose_job_backup",
            .TargetKind = JobDefinition.TargetType.Folder,
            .DefaultVerb = "backup",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_restore",
            .GroupKey = "rail_group_protect",
            .LabelKey = "rail_job_restore",
            .PurposeKey = "purpose_job_restore",
            .TargetKind = JobDefinition.TargetType.File,
            .DefaultVerb = "restore",
            .Reversibility = "reversible"
        })

        Register(New JobDefinition With {
            .Id = "rail_job_backup_verify",
            .GroupKey = "rail_group_protect",
            .LabelKey = "rail_job_backup_verify",
            .PurposeKey = "purpose_job_backup_verify",
            .TargetKind = JobDefinition.TargetType.File,
            .DefaultVerb = "backup verify",
            .Reversibility = "reversible"
        })

        ' Disks group - the .fdd containers of SP-0004 (P6, spec 7.1), one job per verb that makes
        ' sense in a window. The verb is the console's (the P6 brief's grammar); DiskCommands writes
        ' the line. Elevation is the badge of the verbs that attach or detach a disk or create a
        ' scheduled task - the window never starts them elevated itself (T6.22): filedo.exe asks
        ' Windows for consent for that one step, and that step never carries the password.
        '
        ' Destructive are the two that remove a volume's contents for good: Format and Destroy.
        ' Unmount turns destructive on the page when its "without the final save" answer is chosen,
        ' the way the Protect pages do for their dispositions.
        RegisterDisk("list", JobDefinition.TargetType.None, "reversible")
        RegisterDisk("new", JobDefinition.TargetType.File, "reversible")
        RegisterDisk("mount", JobDefinition.TargetType.File, "reversible", elevation:=True)
        RegisterDisk("unmount", JobDefinition.TargetType.File, "reversible", elevation:=True)
        RegisterDisk("info", JobDefinition.TargetType.File, "reversible")
        RegisterDisk("verify", JobDefinition.TargetType.File, "reversible")
        RegisterDisk("export", JobDefinition.TargetType.File, "reversible")
        RegisterDisk("save", JobDefinition.TargetType.File, "reversible", elevation:=True)
        RegisterDisk("compact", JobDefinition.TargetType.File, "reversible")
        ' A grown disk is not shrunk back; nothing on it is lost.
        RegisterDisk("grow", JobDefinition.TargetType.File, "partly reversible")
        RegisterDisk("format", JobDefinition.TargetType.File, "permanent", destructive:=True, elevation:=True)
        RegisterDisk("seal", JobDefinition.TargetType.File, "reversible")
        RegisterDisk("clone", JobDefinition.TargetType.File, "reversible")
        ' The old password stops opening this file; copies made earlier still open with it.
        RegisterDisk("pass", JobDefinition.TargetType.File, "partly reversible")
        RegisterDisk("destroy", JobDefinition.TargetType.File, "permanent", destructive:=True)
        RegisterDisk("auto", JobDefinition.TargetType.File, "reversible", elevation:=True)
        RegisterDisk("add", JobDefinition.TargetType.File, "reversible")
    End Sub

    ' One Disks job: its rail key is rail_job_vd_<verb>, its label that key, and its purpose
    ' purpose_job_vd_<verb> - the names ShellForm derives the purpose from.
    Private Sub RegisterDisk(verb As String, kind As JobDefinition.TargetType, reversibility As String,
                             Optional destructive As Boolean = False, Optional elevation As Boolean = False)
        Register(New JobDefinition With {
            .Id = "rail_job_vd_" & verb,
            .GroupKey = "rail_group_disks",
            .LabelKey = "rail_job_vd_" & verb,
            .PurposeKey = "purpose_job_vd_" & verb,
            .TargetKind = kind,
            .DefaultVerb = verb,
            .IsDestructive = destructive,
            .NeedsElevation = elevation,
            .Reversibility = reversibility
        })
    End Sub

    ' A job takes the command database's elevation for its rail id (FILEDO-0343): Administrator is
    ' asked for when either side says so. Destructiveness and reversibility stay the page's: the
    ' database gives a command's worst case (compare "partly reversible" because a delete rule exists,
    ' unmount destructive because nosave exists), and the pages turn the badge, the accent and the
    ' typed word on for exactly the answer that makes it so. The Phase 2 self-test row
    ' "catalog:jobs-agree" holds the two sides together.
    Private Sub Register(job As JobDefinition)
        Dim cmd = CommandCatalog.ForRailJob(job.Id)
        If cmd IsNot Nothing Then job.NeedsElevation = job.NeedsElevation OrElse cmd.NeedsElevation
        jobs(job.Id) = job
    End Sub

    Public Function GetJob(id As String) As JobDefinition
        If jobs.ContainsKey(id) Then Return jobs(id)
        Return Nothing
    End Function

    Public Function GetAllJobs() As IEnumerable(Of JobDefinition)
        Return jobs.Values
    End Function

End Module

' The CLI's own rule words, in one place because two pages ask for them.
'
' Each combo in the shell shows a plain-language label in the user's language (DupRuleLabelKeys /
' CmpRuleLabelKeys), the line under it explains the rule in detail (DupRuleKeys / CmpRuleKeys),
' and the command preview / runner emits the exact CLI token by index (DupRuleTokens / CmpRuleTokens).
' Keeping the tokens, labels and explanation keys side by side here stops the job page and the expert
' builder from drifting.
Public Module CliRules

    ' `cd` - which copy of a duplicate group is treated as the original (fileduplicates.ParseArguments).
    Public ReadOnly DupRuleTokens As String() = {"", "old", "new", "abc", "xyz"}
    Public ReadOnly DupRuleLabelKeys As String() = {
        "shell_dup_rule_default", "shell_dup_rule_old", "shell_dup_rule_new",
        "shell_dup_rule_abc", "shell_dup_rule_xyz"
    }
    Public ReadOnly DupRuleKeys As String() = {"cdrule_default", "cdrule_old", "cdrule_new", "cdrule_abc", "cdrule_xyz"}

    ' `compare` - which side of a matched pair is deleted, if any (compare.go).
    Public ReadOnly CmpRuleTokens As String() = {
        "", "del source", "del target", "del old", "del new", "del small", "del big",
        "del old target", "del new source", "del small source", "del big target"
    }
    Public ReadOnly CmpRuleLabelKeys As String() = {
        "shell_cmp_rule_none", "shell_cmp_rule_source", "shell_cmp_rule_dest",
        "shell_cmp_rule_old", "shell_cmp_rule_new", "shell_cmp_rule_small", "shell_cmp_rule_big",
        "shell_cmp_rule_old_dest", "shell_cmp_rule_new_source",
        "shell_cmp_rule_small_source", "shell_cmp_rule_big_dest"
    }
    Public ReadOnly CmpRuleKeys As String() = {
        "cmprule_none", "cmprule_source", "cmprule_target", "cmprule_old", "cmprule_new",
        "cmprule_small", "cmprule_big", "cmprule_old_target", "cmprule_new_source",
        "cmprule_small_source", "cmprule_big_target"
    }

    ' Copy is seven verbs in the CLI, not one: the automatic one and the six that state the
    ' strategy outright (main.go). Each has an op_<verb> line of its own and a plain-language dropdown label.
    Public ReadOnly CopyVerbs As String() = {
        "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy"
    }
    Public ReadOnly CopyStrategyLabelKeys As String() = {
        "shell_copy_strat_copy", "shell_copy_strat_fastcopy", "shell_copy_strat_synccopy",
        "shell_copy_strat_balanced", "shell_copy_strat_maxcopy", "shell_copy_strat_smartcopy",
        "shell_copy_strat_safecopy"
    }

End Module

' What a container verb's result says in the user's language (FDSEC-BEHAVIOUR 1.6 section 18). A
' container the reader accepted whose sealed name this PC cannot create - one of the characters
' " < > | or a name over 255 UTF-16 units - stops a restore with exit class 5 and a sentence that
' names the rule and never the name (cmd\filedo\fdsec_safety.go, fdsecDestinationNameError). The
' console's sentence is English; the result card says the same thing in the language of the window.
Public Module FdsecResults

    ' The words every one of the CLI's destination-name refusals carries (fdsecDestinationNameMarker;
    ' a Go test reads this file for it).
    Public Const DestinationNameRefusal As String = "cannot be created on this PC"

    ' The four characters, for the {0} of the sentence: a translation value may not hold the bar
    ' itself (GetDict splits on it), so the characters are supplied here.
    Public ReadOnly RefusedCharacters As String = """ < > " & ChrW(&H7C)

    ' The sentence key for a run of unsecure or reveal that ended in a known container refusal,
    ' or "" for none. Exit codes 20 and 21 stay distinct per FDSEC-BEHAVIOUR 2.0 (sections 7, 7.1, 24):
    ' 20 covers wrong credential, non-container, and tampering together (no marker exists);
    ' 21 covers damaged, truncated, or structurally impossible containers.
    ' Class 14 (I/O) alone is every I/O failure; the marker is what says destination-name.
    Public Function ExitKeyFor(verb As String, code As Integer, output As String) As String
        If verb <> "unsecure" AndAlso verb <> "reveal" Then Return ""
        Select Case code
            Case 14
                If If(output, "").IndexOf(DestinationNameRefusal, StringComparison.Ordinal) >= 0 Then Return "shell_fdsec_dest_name"
            Case 20
                Return "shell_fdsec_credential_or_tamper"
            Case 21
                Return "shell_fdsec_damaged"
        End Select
        Return ""
    End Function

    ' True when a reveal ended cleanly after the user clicked "Remove the copy now":
    ' CLI-EVENT-STREAM keeps verdict = "Stopped" while outcome.go exits 0 for revealClosed.
    ' An aborted reveal before launch exits 16 and remains a genuine Stopped verdict.
    Public Function IsRevealCleanClose(verb As String, res As CliRunResult) As Boolean
        If Not String.Equals(verb, "reveal", StringComparison.OrdinalIgnoreCase) Then Return False
        If res Is Nothing OrElse res.ExitCode <> 0 Then Return False
        Return String.Equals(res.Verdict, "Stopped", StringComparison.OrdinalIgnoreCase)
    End Function

    ' True when a reveal ended cleanly and removed its temporary sandbox copy, either via
    ' "Remove the copy now" (Stopped, exit 0) or when the handler closed it (Done, exit 0, "Reveal closed (").
    Public Function IsRevealCopyRemoved(verb As String, res As CliRunResult) As Boolean
        If IsRevealCleanClose(verb, res) Then Return True
        If Not String.Equals(verb, "reveal", StringComparison.OrdinalIgnoreCase) Then Return False
        If res Is Nothing OrElse res.ExitCode <> 0 Then Return False
        If Not String.Equals(res.Verdict, "Done", StringComparison.OrdinalIgnoreCase) Then Return False
        Return If(res.Output, "").IndexOf("Reveal closed (", StringComparison.Ordinal) >= 0
    End Function

    ' Extracts created container or restored file/folder paths from CLI stdout lines of the form:
    '   OK <source> -> <destination> (<details>)
    ' Applies to secure, unsecure, and reveal (for reveal -rw, which delegates to unsecure).
    Public Function OutputPathsFor(verb As String, output As String) As List(Of String)
        Dim paths As New List(Of String)()
        If String.IsNullOrEmpty(output) Then Return paths
        If Not (String.Equals(verb, "secure", StringComparison.OrdinalIgnoreCase) OrElse
                String.Equals(verb, "unsecure", StringComparison.OrdinalIgnoreCase) OrElse
                String.Equals(verb, "reveal", StringComparison.OrdinalIgnoreCase)) Then
            Return paths
        End If

        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each rawLine In output.Split(New Char() {ChrW(13), ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
            Dim line = rawLine.Trim()
            If Not line.StartsWith("OK ", StringComparison.Ordinal) Then Continue For
            Dim arrowIdx = line.IndexOf(" -> ", 3, StringComparison.Ordinal)
            If arrowIdx < 0 Then Continue For
            Dim rest = line.Substring(arrowIdx + 4).Trim()
            If rest.Length = 0 Then Continue For

            If rest.EndsWith(")", StringComparison.Ordinal) Then
                Dim depth = 0
                Dim stripped = False
                For i = rest.Length - 1 To 0 Step -1
                    Dim ch = rest(i)
                    If ch = ")"c Then
                        depth += 1
                    ElseIf ch = "("c Then
                        depth -= 1
                        If depth = 0 Then
                            If i > 0 AndAlso rest(i - 1) = " "c Then
                                rest = rest.Substring(0, i - 1).Trim()
                                stripped = True
                            End If
                            Exit For
                        End If
                    End If
                Next
                If Not stripped Then
                    Dim fallbackIdx = rest.LastIndexOf(" (", StringComparison.Ordinal)
                    If fallbackIdx > 0 Then rest = rest.Substring(0, fallbackIdx).Trim()
                End If
            End If

            If rest.Length > 0 AndAlso seen.Add(rest) Then
                paths.Add(rest)
            End If
        Next
        Return paths
    End Function

    ' Localization key and ink role for the credential notice under the password box.
    ' Creating a container (secure, backup sec) warns about empty/short/mismatched passwords and no recovery.
    ' Unlocking an existing container (unsecure, reveal, restore, info, verify) shows only a muted empty-password
    ' hint and returns "" once a password is typed (the out-of-sight notice sits right below).
    Public Function CredentialNoticeKey(isCreating As Boolean, password As String, confirmPassword As String,
                                        ByRef role As String) As String
        Dim pwd = If(password, "")
        Dim confirm = If(confirmPassword, "")
        If isCreating Then
            role = "Warning"
            If pwd.Length = 0 Then Return "shell_cred_empty"
            If pwd.Length < 12 Then Return "shell_cred_short"
            If confirm <> pwd Then Return "shell_cred_mismatch"
            role = "TextMuted"
            Return "shell_cred_ok"
        End If

        role = "TextMuted"
        If pwd.Length = 0 Then Return "shell_cred_unlock_empty"
        Return ""
    End Function

End Module

' Output path extraction, numbered-restore detection, and automatic-compression
' summary helpers for Backup and Restore verdict cards (FILEDO-0821).
Public Module BackupResults

    ' Extracts created backup file paths or restored folder paths from CLI stdout:
    '   OK <source> -> <path> (...)
    '   OK -> <containerPath> (sealed, ...)
    '   INCOMPLETE <source> -> <path> (...)
    '   INCOMPLETE -> <containerPath> (sealed, ...)
    '   The zip was kept, as asked: <zipPath> - it is NOT protected...
    Public Function OutputPathsFor(verb As String, output As String) As List(Of String)
        Dim paths As New List(Of String)()
        If String.IsNullOrEmpty(output) Then Return paths
        Dim isBackup = String.Equals(verb, "backup", StringComparison.OrdinalIgnoreCase)
        Dim isRestore = String.Equals(verb, "restore", StringComparison.OrdinalIgnoreCase)
        If Not isBackup AndAlso Not isRestore Then Return paths

        Const KeptZipPrefix As String = "The zip was kept, as asked: "
        Const KeptZipSuffix As String = " - it is NOT protected"

        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        For Each rawLine In output.Split(New Char() {ChrW(13), ChrW(10)}, StringSplitOptions.RemoveEmptyEntries)
            Dim line = rawLine.Trim()

            If isBackup AndAlso line.StartsWith(KeptZipPrefix, StringComparison.Ordinal) Then
                Dim restZip = line.Substring(KeptZipPrefix.Length)
                Dim suffixIdx = restZip.IndexOf(KeptZipSuffix, StringComparison.Ordinal)
                If suffixIdx > 0 Then restZip = restZip.Substring(0, suffixIdx)
                restZip = restZip.Trim()
                If restZip.Length > 0 AndAlso seen.Add(restZip) Then
                    paths.Add(restZip)
                End If
                Continue For
            End If

            Dim searchStart = -1
            If line.StartsWith("OK ", StringComparison.Ordinal) Then
                searchStart = 2
            ElseIf isBackup AndAlso line.StartsWith("INCOMPLETE ", StringComparison.Ordinal) Then
                searchStart = 10
            Else
                Continue For
            End If

            Dim arrowIdx = line.IndexOf(" -> ", searchStart, StringComparison.Ordinal)
            If arrowIdx < 0 Then Continue For
            Dim rest = line.Substring(arrowIdx + 4).Trim()
            If rest.Length = 0 Then Continue For

            rest = StripTrailingDetails(rest)
            If rest.Length > 0 AndAlso seen.Add(rest) Then
                paths.Add(rest)
            End If
        Next
        Return paths
    End Function

    Private Function StripTrailingDetails(text As String) As String
        If Not text.EndsWith(")", StringComparison.Ordinal) Then Return text
        Dim depth = 0
        For i = text.Length - 1 To 0 Step -1
            Dim ch = text(i)
            If ch = ")"c Then
                depth += 1
            ElseIf ch = "("c Then
                depth -= 1
                If depth = 0 Then
                    If i > 0 AndAlso text(i - 1) = " "c Then
                        Return text.Substring(0, i - 1).Trim()
                    End If
                    Exit For
                End If
            End If
        Next
        Dim fallbackIdx = text.LastIndexOf(" (", StringComparison.Ordinal)
        If fallbackIdx > 0 Then Return text.Substring(0, fallbackIdx).Trim()
        Return text
    End Function

    ' True when restore renamed the destination folder to a numbered sibling (e.g. Work-1)
    ' to avoid overwriting an existing folder.
    Public Function IsNumberedRestoreCopy(res As CliRunResult) As Boolean
        If res Is Nothing OrElse res.ResultInfo Is Nothing OrElse res.ResultInfo.Numbers Is Nothing Then Return False
        Dim renamed As Long = 0
        Return TryReadNumberLong(res.ResultInfo.Numbers, "renamedFiles", renamed) AndAlso renamed > 0L
    End Function

    ' Builds a concise one-line plain-language summary when automatic compression ran
    ' during a backup; returns "" when a manual compression level was used.
    Public Function AutoCompressionSummary(verb As String, res As CliRunResult,
                                           Optional dict As Dictionary(Of String, String) = Nothing) As String
        If Not String.Equals(verb, "backup", StringComparison.OrdinalIgnoreCase) OrElse res Is Nothing Then Return ""

        Dim nums = If(res.ResultInfo IsNot Nothing, res.ResultInfo.Numbers, Nothing)
        Dim hadProbe = nums IsNot Nothing AndAlso nums.ContainsKey("probeSeconds")

        Dim probeLevel As Integer = -1
        Dim probeSaving As Double = -1.0
        Dim output = If(res.Output, "")
        Dim m = System.Text.RegularExpressions.Regex.Match(
            output,
            "(?m)^\s*density:\s*level\s+(\d+)\s*\(probe\b[^)\r\n]*?saving\s+(-?\d+(?:\.\d+)?)\s*%")
        If m.Success Then
            hadProbe = True
            Integer.TryParse(m.Groups(1).Value, System.Globalization.NumberStyles.Integer,
                             System.Globalization.CultureInfo.InvariantCulture, probeLevel)
            Double.TryParse(m.Groups(2).Value, System.Globalization.NumberStyles.Float,
                            System.Globalization.CultureInfo.InvariantCulture, probeSaving)
        End If
        If Not hadProbe Then Return ""

        Dim levelLong As Long = -1
        Dim chosenLevel As Integer = probeLevel
        If nums IsNot Nothing AndAlso TryReadNumberLong(nums, "level", levelLong) AndAlso levelLong >= 0 AndAlso levelLong <= 9 Then
            chosenLevel = CInt(levelLong)
        End If
        If chosenLevel < 0 Then Return ""

        Dim activeDict = If(dict, Localization.GetDict(ShellSettings.Language()))
        Dim getText = Function(key As String) As String
                          Dim v As String = Nothing
                          If activeDict IsNot Nothing AndAlso activeDict.TryGetValue(key, v) Then Return v
                          Return Localization.T(key)
                      End Function

        Dim srcBytes As Long = 0
        Dim arcBytes As Long = 0
        If nums IsNot Nothing AndAlso
           TryReadNumberLong(nums, "bytes", srcBytes) AndAlso srcBytes > 0L AndAlso
           TryReadNumberLong(nums, "archiveBytes", arcBytes) AndAlso arcBytes > 0L Then
            Dim savedBytes = srcBytes - arcBytes
            If savedBytes > 0L Then
                Dim savedPct = CInt(Math.Round(savedBytes * 100.0 / srcBytes))
                Return Localization.Format(getText("shell_bk_auto_comp_saved_fmt"),
                                           chosenLevel, ResultSummaryFormatter.FormatBytes(savedBytes), savedPct)
            End If
            Return Localization.Format(getText("shell_bk_auto_comp_nosave_fmt"), chosenLevel)
        End If

        If probeSaving > 0.0 Then
            Return Localization.Format(getText("shell_bk_auto_comp_pct_fmt"), chosenLevel, CInt(Math.Round(probeSaving)))
        End If
        Return Localization.Format(getText("shell_bk_auto_comp_nosave_fmt"), chosenLevel)
    End Function

    Private Function TryReadNumberLong(nums As Dictionary(Of String, Object), key As String, ByRef result As Long) As Boolean
        Dim raw As Object = Nothing
        If nums Is Nothing OrElse Not nums.TryGetValue(key, raw) OrElse raw Is Nothing Then Return False
        If TypeOf raw Is Long Then
            result = DirectCast(raw, Long)
            Return True
        End If
        If TypeOf raw Is Integer Then
            result = CLng(DirectCast(raw, Integer))
            Return True
        End If
        If TypeOf raw Is Double Then
            Dim d = DirectCast(raw, Double)
            If Not Double.IsNaN(d) AndAlso Not Double.IsInfinity(d) Then
                result = CLng(Math.Truncate(d))
                Return True
            End If
            Return False
        End If
        If TypeOf raw Is Decimal Then
            result = CLng(Math.Truncate(DirectCast(raw, Decimal)))
            Return True
        End If
        Return Long.TryParse(raw.ToString(), System.Globalization.NumberStyles.Integer,
                             System.Globalization.CultureInfo.InvariantCulture, result)
    End Function

End Module
