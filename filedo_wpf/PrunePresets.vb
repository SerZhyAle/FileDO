Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Text.RegularExpressions

' The retention rules of `filedo prune` as the Clean page keeps them (FILEDO-1238): one model, the
' built-in starters, the user's saved presets and the command line made from them.
Public NotInheritable Class PrunePreset
    Public Property Name As String = ""
    Public Property OlderThan As String = ""
    Public Property KeepNewest As String = ""
    Public Property MaxSize As String = ""
    Public Property Units As Boolean = False
    Public Property DatedOnly As Boolean = False
    Public Property Excludes As String = ""
    Public Property Pins As String = ""
    Public Property Permanent As Boolean = False

    ' The localization key of what stops a run, or "" when the rules can go to the CLI.
    Friend Function BlockReasonKey() As String
        Dim age = If(OlderThan, "").Trim()
        Dim keep = If(KeepNewest, "").Trim()
        Dim size = If(MaxSize, "").Trim()
        If age = "" AndAlso keep = "" AndAlso size = "" Then Return "shell_prune_need_rule"
        If age <> "" AndAlso (Not Regex.IsMatch(age, "^(\d+(\.\d+)?[a-z]+)+$", RegexOptions.IgnoreCase) OrElse
                              Not Regex.IsMatch(age, "[1-9]")) Then Return "shell_prune_bad_older"
        Dim n As Integer
        If keep <> "" AndAlso Not Integer.TryParse(keep, Globalization.NumberStyles.None,
                                                   Globalization.CultureInfo.InvariantCulture, n) Then Return "shell_prune_bad_keep"
        If size <> "" AndAlso (Not Regex.IsMatch(size, "^\d+(\.\d+)?\s*(b|bytes?|[kmgt](i?b)?)?$", RegexOptions.IgnoreCase) OrElse
                               Not Regex.IsMatch(size, "[1-9]")) Then Return "shell_prune_bad_size"
        Return ""
    End Function

    ' Without apply the line only previews. --yes and --permanent exist only beside --apply.
    Friend Function ToArgs(folder As String, apply As Boolean) As List(Of String)
        Dim args As New List(Of String) From {"prune"}
        If Not String.IsNullOrEmpty(folder) Then args.Add(folder)
        AddValue(args, "--older", OlderThan)
        AddValue(args, "--keep-newest", KeepNewest)
        AddValue(args, "--max-size", MaxSize)
        If Units Then args.Add("--units")
        If Units AndAlso DatedOnly Then args.Add("--dated-only")
        For Each item In SplitList(Excludes)
            AddValue(args, "--exclude", item)
        Next
        For Each item In SplitList(Pins)
            AddValue(args, "--pin", item)
        Next
        If apply Then
            args.Add("--apply")
            If Permanent Then args.Add("--permanent")
            args.Add("--yes")
        End If
        Return args
    End Function

    Private Shared Sub AddValue(args As List(Of String), flag As String, value As String)
        Dim v = If(value, "").Trim()
        If v = "" Then Return
        ' A value that starts with a dash would read as an option of its own.
        If v.StartsWith("-"c) Then
            args.Add(flag & "=" & v)
        Else
            args.Add(flag)
            args.Add(v)
        End If
    End Sub

    Private Shared Function SplitList(text As String) As IEnumerable(Of String)
        Return If(text, "").Split({","c, ";"c}, StringSplitOptions.RemoveEmptyEntries Or StringSplitOptions.TrimEntries)
    End Function

    Friend Function Copy() As PrunePreset
        Return DirectCast(MemberwiseClone(), PrunePreset)
    End Function
End Class

Friend Module PrunePresetStore

    Private NotInheritable Class PresetFile
        Public Property Version As Integer = 1
        Public Property Presets As List(Of PrunePreset) = New List(Of PrunePreset)()
    End Class

    ' The self-test points the store at a scratch file.
    Friend Property PathOverride As String = Nothing

    Friend ReadOnly Property FilePath As String
        Get
            If Not String.IsNullOrEmpty(PathOverride) Then Return PathOverride
            Return Path.Combine(ShellLog.ResolveAppDataDir(), "prune-presets.json")
        End Get
    End Property

    Friend Function BuiltIns(dict As Dictionary(Of String, String)) As List(Of PrunePreset)
        Dim name = Function(key As String) As String
                       Dim v As String = Nothing
                       Return If(dict IsNot Nothing AndAlso dict.TryGetValue(key, v), v, key)
                   End Function
        Return New List(Of PrunePreset) From {
            New PrunePreset With {.Name = name("shell_prune_builtin_temp"), .OlderThan = "14d", .KeepNewest = "10"},
            New PrunePreset With {.Name = name("shell_prune_builtin_runs"), .Units = True, .DatedOnly = True,
                                  .KeepNewest = "5", .MaxSize = "1GB"},
            New PrunePreset With {.Name = name("shell_prune_builtin_downloads"), .OlderThan = "30d", .KeepNewest = "20"}
        }
    End Function

    ' A missing file is an empty list. A file that cannot be read throws, so that a save never
    ' replaces presets it could not load.
    Friend Function Load() As List(Of PrunePreset)
        If Not File.Exists(FilePath) Then Return New List(Of PrunePreset)()
        Dim data = JsonSerializer.Deserialize(Of PresetFile)(File.ReadAllText(FilePath))
        If data Is Nothing OrElse data.Presets Is Nothing OrElse data.Version <> 1 Then
            Throw New InvalidDataException(FilePath)
        End If
        Return data.Presets.Where(Function(p) p IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(p.Name)).ToList()
    End Function

    Friend Sub Save(preset As PrunePreset)
        Dim all = Load()
        Dim at = all.FindIndex(Function(p) SameName(p.Name, preset.Name))
        If at >= 0 Then all(at) = preset.Copy() Else all.Add(preset.Copy())
        Write(all)
    End Sub

    Friend Sub Delete(name As String)
        Dim all = Load()
        If all.RemoveAll(Function(p) SameName(p.Name, name)) > 0 Then Write(all)
    End Sub

    Friend Function SameName(a As String, b As String) As Boolean
        Return String.Equals(a, b, StringComparison.CurrentCultureIgnoreCase)
    End Function

    Private Sub Write(all As List(Of PrunePreset))
        Dim target = FilePath
        Directory.CreateDirectory(Path.GetDirectoryName(target))
        Dim tmp = target & "." & Guid.NewGuid().ToString("N") & ".tmp"
        Try
            File.WriteAllText(tmp, JsonSerializer.Serialize(New PresetFile With {.Presets = all},
                                                            New JsonSerializerOptions With {.WriteIndented = True}))
            File.Move(tmp, target, True)
        Finally
            If File.Exists(tmp) Then File.Delete(tmp)
        End Try
    End Sub

End Module
