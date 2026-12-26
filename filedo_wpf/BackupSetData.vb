Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json

' The data layer of the window over `filedo backup set ..` (FILEDO-1327): the argument lines it
' runs and the models of what the `--json` answer carries. Nothing here decides what is excluded,
' what is a secret or where a file returns to - those rules are the CLI's (package backupset).

' One line ready for CliRunner.ExecuteAsync. The password itself is never in Args: the line names
' the variable and EnvVars carries the value.
Public NotInheritable Class BackupSetLine
    Public ReadOnly Property Args As New List(Of String)()
    Public Property EnvVars As Dictionary(Of String, String) = Nothing
End Class

Public NotInheritable Class BackupSetRunOptions
    Public Property Destination As String = ""
    Public Property Level As Integer = -1
    Public Property Generations As Integer = 0
    Public Property KeepDays As Integer = 0
    Public Property KeepMonthly As Boolean = False
    Public Property Stem As String = ""
    Public Property Seal As Boolean = False
    Public Property KeepZip As Boolean = False
    Public Property SkipLinks As Boolean = False
    Public Property Yes As Boolean = False
    Public Property DryRun As Boolean = False
    ' Read only with Seal. Empty seals with the empty password, as on the Backup page.
    Public Property Password As String = ""
End Class

Public NotInheritable Class BackupSetRemap
    Public ReadOnly Property Prefixes As New List(Of KeyValuePair(Of String, String))()
    Public ReadOnly Property Drives As New List(Of KeyValuePair(Of String, String))()
    Public Property RemapUser As Boolean = False
    ' Empty with RemapUser means the current profile.
    Public Property UserProfile As String = ""
End Class

Public NotInheritable Class BackupSetRestoreOptions
    Public Property Remap As New BackupSetRemap()
    Public ReadOnly Property OnlyItems As New List(Of String)()
    ' keep, replace, newer, rename or fail; empty names no decision.
    Public Property OnConflict As String = ""
    Public Property Permanent As Boolean = False
    Public Property Yes As Boolean = False
    Public Property DryRun As Boolean = False
    ' Nothing for a plain zip, which takes no credential word at all.
    Public Property Password As String = Nothing
End Class

Public NotInheritable Class BackupSetArgs

    Private Shared Function Start(verb As String, ParamArray words As String()) As BackupSetLine
        Dim line As New BackupSetLine()
        line.Args.AddRange({"backup", "set", verb})
        line.Args.AddRange(words)
        Return line
    End Function

    Private Shared Function Finish(line As BackupSetLine) As BackupSetLine
        line.Args.Add("--json")
        Return line
    End Function

    ' A read keeps no history entry.
    Private Shared Function FinishRead(line As BackupSetLine) As BackupSetLine
        line.Args.Add("nohist")
        Return Finish(line)
    End Function

    Private Shared Sub AddEach(line As BackupSetLine, flag As String, values As IEnumerable(Of String))
        If values Is Nothing Then Return
        For Each v In values
            line.Args.Add(flag)
            line.Args.Add(v)
        Next
    End Sub

    Private Shared Sub AddPassword(line As BackupSetLine, password As String)
        If password.Length = 0 Then
            line.Args.Add("p:")
        Else
            line.Args.Add("pe:" & DiskCommands.CredentialEnvName)
            line.EnvVars = New Dictionary(Of String, String) From {{DiskCommands.CredentialEnvName, password}}
        End If
    End Sub

    Public Shared Function Create(name As String,
                           Optional paths As IEnumerable(Of String) = Nothing,
                           Optional excludePaths As IEnumerable(Of String) = Nothing,
                           Optional excludeDirs As IEnumerable(Of String) = Nothing,
                           Optional excludeFiles As IEnumerable(Of String) = Nothing,
                           Optional includeSecrets As IEnumerable(Of String) = Nothing) As BackupSetLine
        Dim line = Start("create", name)
        AddEach(line, "--add", paths)
        AddEach(line, "--exclude-path", excludePaths)
        AddEach(line, "--exclude-dir", excludeDirs)
        AddEach(line, "--exclude-file", excludeFiles)
        AddEach(line, "--include-secret", includeSecrets)
        Return Finish(line)
    End Function

    Public Shared Function Add(name As String, paths As IEnumerable(Of String)) As BackupSetLine
        Dim line = Start("add", name)
        line.Args.AddRange(paths)
        Return Finish(line)
    End Function

    Public Shared Function Remove(name As String, paths As IEnumerable(Of String)) As BackupSetLine
        Dim line = Start("remove", name)
        line.Args.AddRange(paths)
        Return Finish(line)
    End Function

    Public Shared Function Exclude(name As String,
                            Optional paths As IEnumerable(Of String) = Nothing,
                            Optional dirs As IEnumerable(Of String) = Nothing,
                            Optional files As IEnumerable(Of String) = Nothing,
                            Optional takeBack As Boolean = False) As BackupSetLine
        Dim line = Start("exclude", name)
        AddEach(line, "--path", paths)
        AddEach(line, "--dir", dirs)
        AddEach(line, "--file", files)
        If takeBack Then line.Args.Add("--remove")
        Return Finish(line)
    End Function

    Public Shared Function IncludeSecret(name As String, paths As IEnumerable(Of String),
                                  Optional takeBack As Boolean = False) As BackupSetLine
        Dim line = Start("include-secret", name)
        line.Args.AddRange(paths)
        If takeBack Then line.Args.Add("--remove")
        Return Finish(line)
    End Function

    Public Shared Function List() As BackupSetLine
        Return FinishRead(Start("list"))
    End Function

    Public Shared Function Show(name As String) As BackupSetLine
        Return FinishRead(Start("show", name))
    End Function

    ' The window asks before it builds this line, so the line carries the `y`.
    Public Shared Function Delete(name As String) As BackupSetLine
        Return Finish(Start("delete", name, "y"))
    End Function

    Public Shared Function Plan(name As String, Optional skipLinks As Boolean = False) As BackupSetLine
        Dim line = Start("plan", name)
        If skipLinks Then line.Args.Add("skip-links")
        Return FinishRead(line)
    End Function

    Public Shared Function Run(name As String, o As BackupSetRunOptions) As BackupSetLine
        Dim line = Start("run", name)
        If o.Destination.Length > 0 Then line.Args.AddRange({"to", o.Destination})
        If o.Level >= 0 Then line.Args.AddRange({"level", Number(o.Level)})
        If o.Generations > 0 Then line.Args.AddRange({"gen", Number(o.Generations)})
        If o.KeepDays > 0 Then line.Args.AddRange({"keep-days", Number(o.KeepDays)})
        If o.KeepMonthly Then line.Args.Add("keep-monthly")
        If o.Stem.Length > 0 Then line.Args.AddRange({"stem", o.Stem})
        If o.Seal Then
            line.Args.Add("sec")
            AddPassword(line, If(o.Password, ""))
        End If
        If o.KeepZip Then line.Args.Add("keep-zip")
        If o.SkipLinks Then line.Args.Add("skip-links")
        If o.Yes Then line.Args.Add("y")
        If o.DryRun Then line.Args.Add("--dry-run")
        Return Finish(line)
    End Function

    Public Shared Function Map(archive As String, Optional remap As BackupSetRemap = Nothing,
                        Optional password As String = Nothing) As BackupSetLine
        Dim line = Start("map", archive)
        AddRemap(line, remap)
        If password IsNot Nothing Then AddPassword(line, password)
        Return FinishRead(line)
    End Function

    Public Shared Function Restore(archive As String, o As BackupSetRestoreOptions) As BackupSetLine
        Dim line = Start("restore", archive)
        AddRemap(line, o.Remap)
        AddEach(line, "--only", o.OnlyItems)
        If o.OnConflict.Length > 0 Then line.Args.AddRange({"--on-conflict", o.OnConflict})
        If o.Permanent Then line.Args.Add("--permanent")
        If o.Password IsNot Nothing Then AddPassword(line, o.Password)
        If o.Yes Then line.Args.Add("y")
        If o.DryRun Then line.Args.Add("--dry-run")
        Return Finish(line)
    End Function

    Private Shared Sub AddRemap(line As BackupSetLine, remap As BackupSetRemap)
        If remap Is Nothing Then Return
        AddEach(line, "--remap", remap.Prefixes.Select(Function(p) p.Key & "=" & p.Value))
        AddEach(line, "--remap-drive", remap.Drives.Select(Function(p) p.Key & "=" & p.Value))
        If remap.RemapUser Then
            line.Args.Add(If(remap.UserProfile.Length > 0, "--remap-user=" & remap.UserProfile, "--remap-user"))
        End If
    End Sub

    Private Shared Function Number(value As Integer) As String
        Return value.ToString(Globalization.CultureInfo.InvariantCulture)
    End Function

End Class

' The models below mirror the JSON tags of package backupset; names match without regard to case.
' Go writes an empty slice as null, so every list reads a null as empty.

Public NotInheritable Class BackupSetItem
    Public Property Kind As String = ""
    Public Property Path As String = ""
    Public Property Label As String = ""
End Class

Public NotInheritable Class BackupSetExcludeRule
    Public Property Kind As String = ""
    Public Property Pattern As String = ""
    Public Property Item As String = ""
End Class

Public NotInheritable Class BackupSetModel
    Private _items As New List(Of BackupSetItem)()
    Private _excludes As New List(Of BackupSetExcludeRule)()
    Private _secretIncludes As New List(Of String)()

    Public Property SchemaVersion As Integer
    Public Property Name As String = ""
    Public Property CreatedAt As DateTimeOffset
    Public Property UpdatedAt As DateTimeOffset

    Public Property Items As List(Of BackupSetItem)
        Get
            Return _items
        End Get
        Set(value As List(Of BackupSetItem))
            _items = If(value, New List(Of BackupSetItem)())
        End Set
    End Property

    Public Property Excludes As List(Of BackupSetExcludeRule)
        Get
            Return _excludes
        End Get
        Set(value As List(Of BackupSetExcludeRule))
            _excludes = If(value, New List(Of BackupSetExcludeRule)())
        End Set
    End Property

    Public Property SecretIncludes As List(Of String)
        Get
            Return _secretIncludes
        End Get
        Set(value As List(Of String))
            _secretIncludes = If(value, New List(Of String)())
        End Set
    End Property
End Class

Public NotInheritable Class BackupSetPlanItem
    Public Property Id As String = ""
    Public Property Kind As String = ""
    Public Property Path As String = ""
    Public Property Label As String = ""
    Public Property Files As Long
    Public Property Bytes As Long
End Class

Public NotInheritable Class BackupSetRuleCount
    Public Property Kind As String = ""
    Public Property Pattern As String = ""
    Public Property Item As String = ""
    Public Property Matched As Long
End Class

Public NotInheritable Class BackupSetSecret
    Public Property ItemId As String = ""
    Public Property Path As String = ""
    Public Property Rel As String = ""
    Public Property Rule As String = ""
    Public Property Reason As String = ""
End Class

Public NotInheritable Class BackupSetPlanModel
    Private _items As New List(Of BackupSetPlanItem)()
    Private _excludedByRule As New List(Of BackupSetRuleCount)()
    Private _secretExcluded As New List(Of BackupSetSecret)()
    Private _secretIncluded As New List(Of BackupSetSecret)()
    Private _skippedLinks As New List(Of String)()

    Public Property [Set] As BackupSetModel
    Public Property Files As Long
    Public Property Bytes As Long
    Public Property Excluded As Long

    Public Property Items As List(Of BackupSetPlanItem)
        Get
            Return _items
        End Get
        Set(value As List(Of BackupSetPlanItem))
            _items = If(value, New List(Of BackupSetPlanItem)())
        End Set
    End Property

    Public Property ExcludedByRule As List(Of BackupSetRuleCount)
        Get
            Return _excludedByRule
        End Get
        Set(value As List(Of BackupSetRuleCount))
            _excludedByRule = If(value, New List(Of BackupSetRuleCount)())
        End Set
    End Property

    Public Property SecretExcluded As List(Of BackupSetSecret)
        Get
            Return _secretExcluded
        End Get
        Set(value As List(Of BackupSetSecret))
            _secretExcluded = If(value, New List(Of BackupSetSecret)())
        End Set
    End Property

    Public Property SecretIncluded As List(Of BackupSetSecret)
        Get
            Return _secretIncluded
        End Get
        Set(value As List(Of BackupSetSecret))
            _secretIncluded = If(value, New List(Of BackupSetSecret)())
        End Set
    End Property

    Public Property SkippedLinks As List(Of String)
        Get
            Return _skippedLinks
        End Get
        Set(value As List(Of String))
            _skippedLinks = If(value, New List(Of String)())
        End Set
    End Property
End Class

Public NotInheritable Class BackupSetManifestItem
    Public Property Id As String = ""
    Public Property Kind As String = ""
    Public Property OriginalPath As String = ""
    Public Property PortablePath As String = ""
    Public Property ZipPrefix As String = ""
    Public Property Files As Long
    Public Property Bytes As Long
End Class

Public NotInheritable Class BackupSetExcludedSummary
    Public Property UserExcluded As Long
    Public Property SecretExcluded As Long
    Public Property SecretIncluded As Long
    Public Property SkippedLinks As Long
End Class

Public NotInheritable Class BackupSetManifest
    Private _items As New List(Of BackupSetManifestItem)()

    Public Property SchemaVersion As Integer
    Public Property Format As String = ""
    Public Property SetName As String = ""
    Public Property CreatedAt As DateTimeOffset
    Public Property SourceHost As String = ""
    Public Property SourceUser As String = ""
    Public Property SourceUserProfile As String = ""
    Public Property ExcludedSummary As BackupSetExcludedSummary

    Public Property Items As List(Of BackupSetManifestItem)
        Get
            Return _items
        End Get
        Set(value As List(Of BackupSetManifestItem))
            _items = If(value, New List(Of BackupSetManifestItem)())
        End Set
    End Property
End Class

Public NotInheritable Class BackupSetTarget
    Public Property Id As String = ""
    Public Property Kind As String = ""
    Public Property OriginalPath As String = ""
    Public Property TargetPath As String = ""
    Public Property Remapped As Boolean
    Public Property Reason As String = ""
    Public Property Files As Long
    Public Property Bytes As Long
End Class

Public NotInheritable Class BackupSetConflict
    Public Property ItemId As String = ""
    Public Property ArchivePath As String = ""
    Public Property TargetPath As String = ""
    Public Property Dir As Boolean
    Public Property Action As String = ""
    Public Property Reason As String = ""
    Public Property Size As Long
    Public Property ArchiveTime As DateTimeOffset
    Public Property DiskTime As DateTimeOffset
End Class

' What one `backup set` run answered.
Public NotInheritable Class BackupSetAnswer
    Private Const ConflictExitCode As Integer = 10

    Public Property Verdict As String = ""
    Public Property ExitCode As Integer
    Public Property Reason As String = ""
    Public Property Message As String = ""
    Public ReadOnly Property Numbers As New Dictionary(Of String, Long)(StringComparer.Ordinal)

    Public Property SetData As BackupSetModel
    Public Property Sets As New List(Of BackupSetModel)()
    Public Property Plan As BackupSetPlanModel
    Public Property Manifest As BackupSetManifest
    Public Property Targets As New List(Of BackupSetTarget)()
    Public Property Conflicts As New List(Of BackupSetConflict)()

    Public ReadOnly Property IsConflict As Boolean
        Get
            Return ExitCode = ConflictExitCode AndAlso Reason = "conflict"
        End Get
    End Property

    Private Shared ReadOnly Options As New JsonSerializerOptions With {.PropertyNameCaseInsensitive = True}

    ' Nothing when the line is empty or is not one JSON answer this build reads.
    Public Shared Function Parse(answerLine As String) As BackupSetAnswer
        If String.IsNullOrWhiteSpace(answerLine) Then Return Nothing
        Try
            Using doc = JsonDocument.Parse(answerLine)
                Dim root = doc.RootElement
                If root.ValueKind <> JsonValueKind.Object Then Return Nothing
                Dim a As New BackupSetAnswer With {
                    .Verdict = Text(root, "verdict"),
                    .Reason = Text(root, "reason"),
                    .Message = Text(root, "message")
                }
                Dim el As JsonElement
                Dim code As Integer
                If root.TryGetProperty("exitCode", el) AndAlso el.ValueKind = JsonValueKind.Number AndAlso el.TryGetInt32(code) Then
                    a.ExitCode = code
                End If
                If root.TryGetProperty("numbers", el) AndAlso el.ValueKind = JsonValueKind.Object Then
                    For Each p In el.EnumerateObject()
                        Dim n As Long
                        If p.Value.ValueKind = JsonValueKind.Number AndAlso p.Value.TryGetInt64(n) Then a.Numbers(p.Name) = n
                    Next
                End If
                Dim data As JsonElement
                If root.TryGetProperty("data", data) AndAlso data.ValueKind = JsonValueKind.Object Then
                    a.SetData = Read(Of BackupSetModel)(data, "set")
                    a.Sets = If(Read(Of List(Of BackupSetModel))(data, "sets"), a.Sets)
                    a.Plan = Read(Of BackupSetPlanModel)(data, "plan")
                    a.Manifest = Read(Of BackupSetManifest)(data, "manifest")
                    a.Targets = If(Read(Of List(Of BackupSetTarget))(data, "targets"), a.Targets)
                    a.Conflicts = If(Read(Of List(Of BackupSetConflict))(data, "conflicts"), a.Conflicts)
                End If
                Return a
            End Using
        Catch ex As JsonException
            ShellLog.Info("backup set answer not read: " & ex.GetType().Name)
            Return Nothing
        End Try
    End Function

    ' The answer of a finished run; the exit code is the process's own.
    Public Shared Function FromRun(run As CliRunResult) As BackupSetAnswer
        Dim a = Parse(run?.AnswerLine)
        If a IsNot Nothing Then a.ExitCode = run.ExitCode
        Return a
    End Function

    Private Shared Function Text(obj As JsonElement, name As String) As String
        Dim el As JsonElement
        If obj.TryGetProperty(name, el) AndAlso el.ValueKind = JsonValueKind.String Then Return If(el.GetString(), "")
        Return ""
    End Function

    Private Shared Function Read(Of T As Class)(data As JsonElement, name As String) As T
        Dim el As JsonElement
        If Not data.TryGetProperty(name, el) OrElse el.ValueKind = JsonValueKind.Null Then Return Nothing
        Return el.Deserialize(Of T)(Options)
    End Function

End Class
