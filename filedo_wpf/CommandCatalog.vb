Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Reflection
Imports System.Text.Json
Imports System.Text.RegularExpressions

' The central command database (FILEDO-0341) as the window reads it (FILEDO-0343).
'
' catalog/commands.json (structure) and catalog/i18n/<lang>.json (five-language prose) are embedded
' into filedo_win.exe by FileDOWpf.vbproj, so the Command page, the command picker, the About
' operations guide, the option tooltips and the guided jobs' safety metadata all read the same
' records the console's manifest is projected from. Nothing here is hand-kept: a new command is a
' catalog row and its five i18n entries, and the window lists it on the next build.
'
' A catalog that cannot be read leaves every list empty rather than stopping the window; the
' Phase 2 self-test row "catalog:loaded" turns that into a red result.

Public NotInheritable Class CatalogParam
    Public Property Id As String = ""
    Public Property Spelling As String = ""
    Public Property Position As String = "flag"
    Public Property Kind As String = "bool"
    Public Property Min As String = ""
    Public Property Max As String = ""
    Public Property Unit As String = ""
    Public Property Values As String() = Array.Empty(Of String)()
    Public Property DefaultValue As String = ""
    Public Property Required As Boolean
    Public Property ConflictsWith As String() = Array.Empty(Of String)()
    Public Property IsShared As Boolean

    ' "0..9", "1.. items", "sha256, sha1, md5" or "" - the hint written beside an option.
    Public Function RangeHint() As String
        If Values.Length > 0 Then Return String.Join(", ", Values)
        If Min = "" AndAlso Max = "" Then Return ""
        Dim r = Min & ".." & Max
        If Unit <> "" AndAlso Unit <> "duration" AndAlso Unit <> "bytes" Then r &= " " & Unit
        Return r
    End Function

    ' True when the typed value is allowed: an int inside min..max, a size or a duration in the
    ' console's notation. Empty is always allowed here; Required is checked by the page.
    Public Function Accepts(value As String) As Boolean
        Dim v = If(value, "").Trim()
        If v = "" Then Return True
        Select Case Kind
            Case "int"
                Dim n As Long
                If Not Long.TryParse(v, System.Globalization.NumberStyles.Integer, System.Globalization.CultureInfo.InvariantCulture, n) Then Return False
                Dim lo As Long, hi As Long
                If Min <> "" AndAlso Long.TryParse(Min, lo) AndAlso n < lo Then Return False
                If Max <> "" AndAlso Long.TryParse(Max, hi) AndAlso n > hi Then Return False
                Return True
            Case "size"
                Return Regex.IsMatch(v, "^\d+(\.\d+)?\s*([KMGT]i?B?|B)?$",
                                                            RegexOptions.IgnoreCase)
            Case "duration"
                Return Regex.IsMatch(v, "^(\d+(\.\d+)?(ns|us|ms|s|m|h|d))+$",
                                                            RegexOptions.IgnoreCase)
            Case "enum"
                Return Values.Length = 0 OrElse Values.Contains(v, StringComparer.OrdinalIgnoreCase)
            Case Else
                Return True
        End Select
    End Function

    ' The console words for one value of this option, in the order the console reads them.
    Public Function Emit(value As String) As IEnumerable(Of String)
        Dim words As New List(Of String)()
        Dim spelled = Spelling.Split(New Char() {" "c}, StringSplitOptions.RemoveEmptyEntries)
        If Kind = "bool" Then
            words.AddRange(spelled)
            Return words
        End If
        If Position <> "positional" AndAlso Spelling.IndexOf("|"c) < 0 Then words.AddRange(spelled)
        words.Add(value)
        Return words
    End Function
End Class

Public NotInheritable Class CatalogTarget
    Public Property Kind As String = ""
    Public Property Role As String = ""
End Class

Public NotInheritable Class CatalogCommand
    ' The database id ("vd.mount", "app.status"): the key of the command's prose in catalog/i18n/<lang>.json.
    Public Property Id As String = ""
    Public Property Name As String = ""
    Public Property Family As String = ""
    Public Property Group As String = ""
    Public Property Grammar As String = ""
    Public Property Aliases As String() = Array.Empty(Of String)()
    Public Property Audience As String = "user"
    Public Property Targets As CatalogTarget() = Array.Empty(Of CatalogTarget)()
    Public Property SharedOptionRefs As String() = Array.Empty(Of String)()
    Public Property Parameters As CatalogParam() = Array.Empty(Of CatalogParam)()
    Public Property Reversibility As String = ""
    Public Property IsDestructive As Boolean
    Public Property DestructiveWhen As String() = Array.Empty(Of String)()
    Public Property NeedsElevation As Boolean
    Public Property ConfirmationWord As String = ""
    Public Property Examples As String() = Array.Empty(Of String)()
    Public Property RailJobId As String = ""
    Public Property ShowInCommandPage As Boolean
    Public Property ShowInGuide As Boolean

    ' The kinds of object the command works on (its target, source or container), never "none".
    Public Function ObjectKinds() As String()
        Return Targets.Where(Function(t) t.Role <> "destination" AndAlso t.Kind <> "none").
                       Select(Function(t) t.Kind).Distinct().ToArray()
    End Function

    Public Function TakesNoTarget() As Boolean
        Return ObjectKinds().Length = 0
    End Function

    Public Function HasDestination() As Boolean
        Return Targets.Any(Function(t) t.Role = "destination")
    End Function

    Public Function TakesKind(kind As String) As Boolean
        Return ObjectKinds().Contains(kind)
    End Function

    ' One of the guide's three safety levels: read-only, undoable or permanent.
    Public Function SafetyLevel() As String
        Select Case Reversibility
            Case "read-only" : Return "read-only"
            Case "permanent" : Return "permanent"
            Case Else : Return "reversible"
        End Select
    End Function

    ' The first example with the console's real file name.
    Public Function Example() As String
        If Examples.Length = 0 Then Return ""
        Dim line = Examples(0)
        If line.StartsWith("filedo ", StringComparison.Ordinal) Then line = "filedo.exe " & line.Substring(7)
        Return line
    End Function

    Public Function FindParam(id As String) As CatalogParam
        Return Parameters.FirstOrDefault(Function(p) String.Equals(p.Id, id, StringComparison.Ordinal))
    End Function
End Class

Public Module CommandCatalog

    ' The guide's group order; "disks" is the Disk Manager's and is listed, not built, on the Command page.
    Public ReadOnly GroupOrder As String() = {"check", "tidy", "copy", "erase", "protect", "disks", "tools"}

    ' The guide's object filter: each choice and the catalog kinds it covers.
    Public ReadOnly ObjectFilters As String() = {"device", "folder", "file", "network", "container"}

    Private ReadOnly _gate As New Object()
    Private _commands As CatalogCommand()
    Private _shared As Dictionary(Of String, CatalogParam)
    Private ReadOnly _texts As New Dictionary(Of String, JsonElement)(StringComparer.Ordinal)
    Private _loadError As String = ""

    Public ReadOnly Property LoadError As String
        Get
            EnsureLoaded()
            Return _loadError
        End Get
    End Property

    Public ReadOnly Property Commands As CatalogCommand()
        Get
            EnsureLoaded()
            Return _commands
        End Get
    End Property

    Public Function SharedOption(id As String) As CatalogParam
        EnsureLoaded()
        Dim p As CatalogParam = Nothing
        If _shared.TryGetValue(id, p) Then Return p
        Return Nothing
    End Function

    ' The catalog record of a word: its name, an alias, or one of the window's own variants of a
    ' catalog command ("backup sec" is backup with sec, "query" is query system). Nothing for "help".
    Public Function Resolve(word As String) As CatalogCommand
        If String.IsNullOrWhiteSpace(word) Then Return Nothing
        Dim w = word.Trim()
        Select Case w
            Case "backup sec" : w = "backup"
            Case "query" : w = "query system"
        End Select
        Dim cmds = Commands
        Dim hit = cmds.FirstOrDefault(Function(c) String.Equals(c.Name, w, StringComparison.OrdinalIgnoreCase))
        If hit IsNot Nothing Then Return hit
        Return cmds.FirstOrDefault(Function(c) c.Aliases.Contains(w, StringComparer.OrdinalIgnoreCase))
    End Function

    Public Function ForRailJob(jobId As String) As CatalogCommand
        If String.IsNullOrEmpty(jobId) Then Return Nothing
        Return Commands.FirstOrDefault(Function(c) String.Equals(c.RailJobId, jobId, StringComparison.Ordinal))
    End Function

    ' The user commands the guide and the picker list, in group order then catalog order.
    Public Function GuideCommands() As CatalogCommand()
        Return Commands.Where(Function(c) c.Audience = "user" AndAlso c.ShowInGuide).
                        OrderBy(Function(c) Math.Max(Array.IndexOf(GroupOrder, c.Group), 0)).ToArray()
    End Function

    ' True when a command works on an object of the guide's filter choice ("" is every command).
    Public Function MatchesObject(cmd As CatalogCommand, filter As String) As Boolean
        If String.IsNullOrEmpty(filter) Then Return True
        Dim kinds = cmd.ObjectKinds()
        Select Case filter
            Case "container" : Return kinds.Any(Function(k) k = "fdd-container" OrElse k = "fdsec-container" OrElse k = "partition")
            Case "file" : Return kinds.Any(Function(k) k = "file" OrElse k = "mask" OrElse k = "list-file")
            Case Else : Return kinds.Contains(filter)
        End Select
    End Function

    ' ---- five-language prose ------------------------------------------------------------------

    ' The prose of a command is keyed by its database id ("vd.mount", "app.status"), not by the spoken name
    ' ("vd mount", "status"): the two agree only for words like "backup". Reading by name left every
    ' vd, query, vm and window command without its description, paragraphs and option meanings.
    Private Function TextKey(name As String) As String
        Dim c = Resolve(name)
        Return If(c IsNot Nothing AndAlso c.Id <> "", c.Id, name)
    End Function

    Public Function CommandText(name As String, field As String, Optional lang As String = Nothing) As String
        Return Lookup(lang, {"commands", TextKey(name), field})
    End Function

    Public Function ParamText(cmd As CatalogCommand, p As CatalogParam, field As String, Optional lang As String = Nothing) As String
        If p Is Nothing Then Return ""
        If p.IsShared Then Return Lookup(lang, {"sharedOptions", p.Id, field})
        If cmd Is Nothing Then Return ""
        Return Lookup(lang, {"commands", If(cmd.Id <> "", cmd.Id, cmd.Name), "params", p.Id, field})
    End Function

    Public Function KindLabel(kind As String, Optional lang As String = Nothing) As String
        Return Lookup(lang, {"targetKinds", kind, "label"})
    End Function

    Public Function SafetyBadge(key As String, Optional lang As String = Nothing) As String
        Return Lookup(lang, {"safetyBadges", key})
    End Function

    Public Function GroupLabel(group As String, Optional lang As String = Nothing) As String
        Dim v = Lookup(lang, {"groups", group})
        Return If(v = "", group, v)
    End Function

    ' The three paragraphs of the full explanation: what it does, when to use it, what it changes.
    Public Function FullText(name As String, Optional lang As String = Nothing) As String
        Dim paragraphs As String() = {CommandText(name, "whatItDoes", lang), CommandText(name, "whenToUse", lang),
                                      CommandText(name, "whatItChanges", lang)}
        Return String.Join(Environment.NewLine & Environment.NewLine, paragraphs.Where(Function(s) s <> ""))
    End Function

    ' The comma-separated object labels of a command ("Drive, Folder, File").
    Public Function ObjectsText(cmd As CatalogCommand, Optional lang As String = Nothing) As String
        Dim kinds = cmd.ObjectKinds()
        If kinds.Length = 0 Then kinds = {"none"}
        Return String.Join(", ", kinds.Select(Function(k) If(KindLabel(k, lang) = "", k, KindLabel(k, lang))))
    End Function

    ' The safety badges of a command: its level, then Administrator and typed confirmation when they apply.
    Public Function SafetyText(cmd As CatalogCommand, Optional lang As String = Nothing) As String
        Dim parts As New List(Of String) From {SafetyBadge(cmd.Reversibility, lang)}
        If parts(0) = "" Then parts(0) = SafetyBadge(cmd.SafetyLevel(), lang)
        If cmd.NeedsElevation Then parts.Add(SafetyBadge("needs-elevation", lang))
        If cmd.ConfirmationWord <> "" Then parts.Add(SafetyBadge("destructive", lang) & " (" & cmd.ConfirmationWord & ")")
        Return String.Join(" - ", parts.Where(Function(s) s <> ""))
    End Function

    Private Function Lookup(lang As String, path As String()) As String
        Dim want = If(String.IsNullOrEmpty(lang), ShellSettings.Language(), lang)
        Dim v = LookupIn(want, path)
        If v = "" AndAlso want <> "en" Then v = LookupIn("en", path)
        Return v
    End Function

    Private Function LookupIn(lang As String, path As String()) As String
        EnsureLoaded()
        Dim root As JsonElement
        If Not _texts.TryGetValue(lang, root) Then Return ""
        Dim cur = root
        For Each part In path
            If cur.ValueKind <> JsonValueKind.Object Then Return ""
            Dim nxt As JsonElement
            If Not cur.TryGetProperty(part, nxt) Then Return ""
            cur = nxt
        Next
        Return If(cur.ValueKind = JsonValueKind.String, cur.GetString(), "")
    End Function

    ' ---- loading -------------------------------------------------------------------------------

    Private Sub EnsureLoaded()
        If _commands IsNot Nothing Then Return
        SyncLock _gate
            If _commands IsNot Nothing Then Return
            Dim cmds As New List(Of CatalogCommand)()
            Dim sharedOpts As New Dictionary(Of String, CatalogParam)(StringComparer.Ordinal)
            Try
                Using doc = JsonDocument.Parse(ReadResource("FileDOWpf.catalog.commands.json"))
                    Dim root = doc.RootElement
                    For Each so In Arr(root, "sharedOptions")
                        Dim p = ReadParam(so)
                        p.IsShared = True
                        sharedOpts(p.Id) = p
                    Next
                    For Each c In Arr(root, "commands")
                        cmds.Add(ReadCommand(c))
                    Next
                End Using
                For Each lang In Localization.Languages
                    Dim doc = JsonDocument.Parse(ReadResource("FileDOWpf.catalog.i18n." & lang & ".json"))
                    _texts(lang) = doc.RootElement.Clone()
                    doc.Dispose()
                Next
            Catch ex As Exception
                ' A named cause, never the exception's own text (APP-BEHAVIOUR rule 6): the log has the rest.
                _loadError = ex.GetType().Name
                ShellLog.Write("read the command catalog", ex)
            End Try
            _shared = sharedOpts
            _commands = cmds.ToArray()
        End SyncLock
    End Sub

    Private Function ReadResource(name As String) As String
        Using s = Assembly.GetExecutingAssembly().GetManifestResourceStream(name)
            If s Is Nothing Then Throw New FileNotFoundException("embedded resource is missing", name)
            Using r As New StreamReader(s, System.Text.Encoding.UTF8)
                Return r.ReadToEnd()
            End Using
        End Using
    End Function

    Private Function ReadCommand(c As JsonElement) As CatalogCommand
        Dim cmd As New CatalogCommand With {
            .Id = Str(c, "id"),
            .Name = Str(c, "name"),
            .Family = Str(c, "family"),
            .Group = Str(c, "group"),
            .Grammar = Str(c, "grammar"),
            .Aliases = Strs(c, "aliases"),
            .Audience = Str(c, "audience"),
            .SharedOptionRefs = Strs(c, "sharedOptionRefs"),
            .Targets = Arr(c, "targets").Select(Function(t) New CatalogTarget With {.Kind = Str(t, "kind"), .Role = Str(t, "role")}).ToArray(),
            .Parameters = Arr(c, "parameters").Select(Function(p) ReadParam(p)).ToArray(),
            .Examples = Arr(c, "examples").Select(Function(e) Str(e, "line")).Where(Function(l) l <> "").ToArray()
        }
        Dim safety As JsonElement
        If c.TryGetProperty("safety", safety) AndAlso safety.ValueKind = JsonValueKind.Object Then
            cmd.Reversibility = Str(safety, "reversibility")
            cmd.IsDestructive = Bool(safety, "isDestructive")
            cmd.DestructiveWhen = Strs(safety, "destructiveWhen")
            cmd.NeedsElevation = Bool(safety, "needsElevation")
            cmd.ConfirmationWord = Str(safety, "confirmationWord")
        End If
        Dim ui As JsonElement
        If c.TryGetProperty("ui", ui) AndAlso ui.ValueKind = JsonValueKind.Object Then
            cmd.RailJobId = Str(ui, "railJobId")
            cmd.ShowInCommandPage = Bool(ui, "showInCommandPage")
            cmd.ShowInGuide = Bool(ui, "showInGuide")
        End If
        Return cmd
    End Function

    Private Function ReadParam(p As JsonElement) As CatalogParam
        Return New CatalogParam With {
            .Id = Str(p, "id"),
            .Spelling = Str(p, "spelling"),
            .Position = If(Str(p, "position") = "", "flag", Str(p, "position")),
            .Kind = Str(p, "kind"),
            .Min = Str(p, "min"),
            .Max = Str(p, "max"),
            .Unit = Str(p, "unit"),
            .Values = Strs(p, "values"),
            .DefaultValue = Str(p, "default"),
            .Required = Bool(p, "required"),
            .ConflictsWith = Strs(p, "conflictsWith")
        }
    End Function

    Private Function Arr(e As JsonElement, name As String) As IEnumerable(Of JsonElement)
        Dim v As JsonElement
        If e.ValueKind = JsonValueKind.Object AndAlso e.TryGetProperty(name, v) AndAlso v.ValueKind = JsonValueKind.Array Then
            Return v.EnumerateArray().ToArray()
        End If
        Return Array.Empty(Of JsonElement)()
    End Function

    ' A scalar as text: strings as they are, numbers and booleans in invariant form, null as "".
    Private Function Str(e As JsonElement, name As String) As String
        Dim v As JsonElement
        If e.ValueKind <> JsonValueKind.Object OrElse Not e.TryGetProperty(name, v) Then Return ""
        Select Case v.ValueKind
            Case JsonValueKind.String : Return v.GetString()
            Case JsonValueKind.Number : Return v.GetRawText()
            Case JsonValueKind.True : Return "true"
            Case JsonValueKind.False : Return "false"
            Case Else : Return ""
        End Select
    End Function

    Private Function Strs(e As JsonElement, name As String) As String()
        Return Arr(e, name).Where(Function(x) x.ValueKind = JsonValueKind.String).Select(Function(x) x.GetString()).ToArray()
    End Function

    Private Function Bool(e As JsonElement, name As String) As Boolean
        Dim v As JsonElement
        Return e.ValueKind = JsonValueKind.Object AndAlso e.TryGetProperty(name, v) AndAlso v.ValueKind = JsonValueKind.True
    End Function

End Module
