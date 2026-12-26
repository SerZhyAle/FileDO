Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Text

' The data layer of the backup set window (FILEDO-1327): argument lines, and the models read from
' answers `filedo backup set .. --json` really wrote (paths and names replaced with demo ones).
Friend Module SelfTestBackupSet

    Friend Sub RunChecks(check As Action(Of String, Boolean, String))
        CheckLines(check)
        CheckAnswers(check)
    End Sub

    Private Sub CheckLines(check As Action(Of String, Boolean, String))
        Dim paths = {"D:\My Files\", "D:\Data\", "D:\Фото"}
        Dim add = BackupSetArgs.Add("Work set", paths)
        Dim joined = ArgQuoting.JoinArgs(add.Args)
        check("backup-set:line-quoting",
              joined = "backup set add ""Work set"" ""D:\My Files\\"" D:\Data\ D:\Фото --json", joined)
        check("backup-set:line-round-trip", ArgQuoting.SplitArgs(joined).SequenceEqual(add.Args), joined)

        Dim run = BackupSetArgs.Run("Work", New BackupSetRunOptions With {.Seal = True, .Password = "s3 cret"})
        joined = ArgQuoting.JoinArgs(run.Args)
        check("backup-set:line-password",
              joined = "backup set run Work sec pe:" & DiskCommands.CredentialEnvName & " --json" AndAlso
              run.EnvVars IsNot Nothing AndAlso run.EnvVars(DiskCommands.CredentialEnvName) = "s3 cret", joined)

        Dim pack = Function(destination As String, level As String, seal As Boolean, keepZip As Boolean, skipLinks As Boolean)
                       Return ArgQuoting.JoinArgs(BackupSetArgs.Run("Work",
                           BackupSetsPageSpec.PackOptions(destination, level, seal, keepZip, skipLinks, "")).Args)
                   End Function
        joined = pack("D:\Out", "", False, False, False)
        check("backup-set:pack-destination", joined = "backup set run Work to D:\Out --json", joined)
        joined = pack("", "0", False, False, False)
        check("backup-set:pack-level", joined = "backup set run Work level 0 --json", joined)
        joined = pack("", "", True, False, False)
        check("backup-set:pack-seal", joined = "backup set run Work sec p: --json", joined)
        joined = pack("", "", True, True, False)
        check("backup-set:pack-keep-zip", joined = "backup set run Work sec p: keep-zip --json", joined)
        joined = pack("", "", False, True, True)
        check("backup-set:pack-skip-links", joined = "backup set run Work skip-links --json", joined)

        joined = ArgQuoting.JoinArgs(BackupSetArgs.Delete("Work").Args)
        check("backup-set:line-delete", joined = "backup set delete Work y --json", joined)

        Dim choices As New BackupSetsPageSpec.BackupSetOpenChoices()
        choices.Remap.Prefixes.Add(New KeyValuePair(Of String, String)("D:\Docs", "E:\Back"))
        choices.Remap.Drives.Add(New KeyValuePair(Of String, String)("D", "E"))
        choices.Remap.RemapUser = True
        choices.Only.Add("01_Docs")
        choices.OnConflict = "newer"
        joined = ArgQuoting.JoinArgs(BackupSetArgs.Restore("a.zip", choices.Options(dryRun:=False)).Args)
        check("backup-set:open-restore",
              joined = "backup set restore a.zip --remap D:\Docs=E:\Back --remap-drive D=E --remap-user --only 01_Docs --on-conflict newer --json", joined)
        joined = ArgQuoting.JoinArgs(BackupSetArgs.Restore("a.zip", choices.Options(dryRun:=True)).Args)
        check("backup-set:open-dry-run",
              joined = "backup set restore a.zip --remap D:\Docs=E:\Back --remap-drive D=E --remap-user --only 01_Docs --dry-run --json", joined)
    End Sub

    Private Sub CheckAnswers(check As Action(Of String, Boolean, String))
        Dim lines As String() = Nothing
        Using s = Assembly.GetExecutingAssembly().GetManifestResourceStream("FileDOWpf.backupset.answers.jsonl")
            If s IsNot Nothing Then
                Using r As New StreamReader(s, Encoding.UTF8)
                    lines = r.ReadToEnd().Split({ControlChars.Cr, ControlChars.Lf}, StringSplitOptions.RemoveEmptyEntries)
                End Using
            End If
        End Using
        If lines Is Nothing OrElse lines.Length <> 5 Then
            check("backup-set:answers", False, "missing FileDOWpf.backupset.answers.jsonl or not five lines")
            Return
        End If

        ' show, list, plan, map, restore conflict
        Dim show = BackupSetAnswer.Parse(lines(0))
        check("backup-set:show",
              show?.SetData IsNot Nothing AndAlso show.ExitCode = 0 AndAlso show.SetData.Name = "Work" AndAlso
              show.SetData.Items.Count = 2 AndAlso show.SetData.Items(1).Path = "D:\Demo\Фото" AndAlso
              show.SetData.Excludes.Single().Pattern = "*.tmp" AndAlso show.SetData.SecretIncludes.Count = 0, "")

        Dim list = BackupSetAnswer.Parse(lines(1))
        check("backup-set:list",
              list IsNot Nothing AndAlso list.Sets.Count = 1 AndAlso list.Numbers("count") = 1 AndAlso
              list.Sets(0).Items(0).Path = "D:\Demo\My Docs", "")

        Dim plan = BackupSetAnswer.Parse(lines(2))
        check("backup-set:plan",
              plan?.Plan IsNot Nothing AndAlso plan.Plan.Set.Name = "Work" AndAlso plan.Plan.Files = 2 AndAlso
              plan.Plan.Bytes = 9 AndAlso plan.Plan.Items(1).Id = "02_Фото" AndAlso
              plan.Plan.ExcludedByRule.Single().Matched = 0 AndAlso plan.Plan.SecretExcluded.Single().Rule = ".env" AndAlso
              plan.Plan.SecretIncluded.Count = 0 AndAlso plan.Numbers("secretExcluded") = 1, "")

        Dim map = BackupSetAnswer.Parse(lines(3))
        check("backup-set:map",
              map?.Manifest IsNot Nothing AndAlso map.Manifest.SetName = "Work" AndAlso map.Manifest.SourceHost = "DEMO-PC" AndAlso
              map.Manifest.Items.Count = 2 AndAlso map.Manifest.Items(0).ZipPrefix = "01_My Docs/" AndAlso
              map.Manifest.ExcludedSummary.SecretExcluded = 1 AndAlso map.Targets.Count = 2 AndAlso
              map.Targets(0).TargetPath = "D:\Demo\My Docs" AndAlso Not map.Targets(0).Remapped, "")

        Dim refused = BackupSetAnswer.Parse(lines(4))
        check("backup-set:conflict",
              refused IsNot Nothing AndAlso refused.IsConflict AndAlso refused.ExitCode = 10 AndAlso
              refused.Numbers("conflictFiles") = 1 AndAlso refused.Conflicts.Single().Size = 5 AndAlso
              refused.Conflicts(0).TargetPath = "D:\Demo\My Docs\a.txt" AndAlso refused.Targets.Count = 2, "")
    End Sub

End Module
