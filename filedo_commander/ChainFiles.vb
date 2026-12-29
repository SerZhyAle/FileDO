Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Encodings.Web
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports Sza.AtomicFile

' Chain buttons (FILEDO-0433): the saved chain definition FileDO's "chain --file" reads, as the editor
' holds it, and the three words Commander fills in at each run. FileDO's own placeholders ({items},
' {s1.artifact}) are left to FileDO.

Public NotInheritable Class ChainStep
    Public Const NoInput As Integer = -1
    Public Const Selection As Integer = 0

    Public Property Name As String = ""
    Public Property Verb As String = ""
    ' NoInput, Selection, or the number (from 1) of the earlier step whose result this one takes.
    Public Property Input As Integer = NoInput
    ' Which result of that step.
    Public Property Field As String = "artifact"
    ' Everything after the input, as typed; quotes group words.
    Public Property Options As String = ""

    Public Sub New()
    End Sub

    Public Sub New(verb As String, input As Integer, options As String)
        Me.Verb = verb
        Me.Input = input
        Me.Options = options
    End Sub
End Class

Public NotInheritable Class ChainDefinition
    Public Property Name As String = ""
    Public ReadOnly Property Steps As New List(Of ChainStep)()

    Private Function StepName(index As Integer) As String
        Dim name = Steps(index).Name
        Return If(String.IsNullOrEmpty(name), "s" & (index + 1).ToString(Globalization.CultureInfo.InvariantCulture), name)
    End Function

    ' The text key of why the chain cannot be saved, or Nothing.
    Public Function Refusal() As String
        If Steps.Count = 0 Then Return "chain.refuse.steps"
        For i = 0 To Steps.Count - 1
            Dim s = Steps(i)
            If String.IsNullOrWhiteSpace(s.Verb) OrElse s.Verb.Trim().IndexOf(" "c) >= 0 Then Return "chain.refuse.steps"
            If s.Input > i Then Return "chain.refuse.input"
            If BarSecrets.HasPassword(s.Options) Then Return "chain.refuse.secret"
        Next
        Return Nothing
    End Function

    Public Function ArgsOf(index As Integer) As List(Of String)
        Dim s = Steps(index)
        Dim args As New List(Of String) From {s.Verb.Trim()}
        If s.Input = ChainStep.Selection Then
            args.Add("--items-from")
            args.Add(ChainFiles.ItemsToken)
        ElseIf s.Input > 0 Then
            args.Add("{" & StepName(s.Input - 1) & "." & s.Field & "}")
        End If
        args.AddRange(JobPlanner.SplitArgs(s.Options))
        Return args
    End Function

    Public Function ToJson() As String
        Dim list As New JsonArray()
        For i = 0 To Steps.Count - 1
            Dim args As New JsonArray()
            For Each a In ArgsOf(i)
                args.Add(JsonValue.Create(a))
            Next
            list.Add(New JsonObject() From {{"name", JsonValue.Create(StepName(i))}, {"args", args}})
        Next
        Return New JsonObject() From {{"name", JsonValue.Create(Name)}, {"steps", list}}.ToJsonString(ChainFiles.Readable)
    End Function

    ' The definition as the editor can hold it, or Nothing: a chain written by hand with anything more
    ' (gates, command lines, an error rule) is run as it is and never rewritten.
    Public Shared Function Parse(text As String) As ChainDefinition
        Try
            Dim root = TryCast(JsonNode.Parse(text), JsonObject)
            If root Is Nothing OrElse root.Any(Function(p) p.Key <> "name" AndAlso p.Key <> "steps") Then Return Nothing
            Dim list = TryCast(root("steps"), JsonArray)
            If list Is Nothing OrElse list.Count = 0 Then Return Nothing
            Dim made As New ChainDefinition() With {.Name = If(CStr(root("name")), "")}
            For Each node In list
                Dim entry = TryCast(node, JsonObject)
                If entry Is Nothing OrElse entry.Any(Function(p) p.Key <> "name" AndAlso p.Key <> "args") Then Return Nothing
                Dim args = DirectCast(entry("args"), JsonArray).Select(Function(a) CStr(a)).ToList()
                If args.Count = 0 OrElse args.Any(Function(a) String.IsNullOrEmpty(a) OrElse a.Contains(""""c)) Then Return Nothing
                Dim s As New ChainStep() With {.Name = If(CStr(entry("name")), ""), .Verb = args(0)}
                Dim taken = 1
                If args.Count >= 3 AndAlso args(1) = "--items-from" AndAlso args(2) = ChainFiles.ItemsToken Then
                    s.Input = ChainStep.Selection
                    taken = 3
                ElseIf args.Count >= 2 AndAlso args(1).Length > 2 AndAlso args(1)(0) = "{"c AndAlso args(1)(args(1).Length - 1) = "}"c Then
                    Dim inner = args(1).Substring(1, args(1).Length - 2)
                    Dim dot = inner.IndexOf("."c)
                    If dot > 0 Then
                        For i = 0 To made.Steps.Count - 1
                            If made.StepName(i) <> inner.Substring(0, dot) Then Continue For
                            s.Input = i + 1
                            s.Field = inner.Substring(dot + 1)
                            taken = 2
                        Next
                    End If
                End If
                s.Options = String.Join(" ", args.Skip(taken).Select(Function(a) If(a.Any(AddressOf Char.IsWhiteSpace), """" & a & """", a)))
                made.Steps.Add(s)
            Next
            Return made
        Catch
            Return Nothing
        End Try
    End Function
End Class

Public NotInheritable Class ChainFiles

    Public Const FolderName As String = "chains"
    Public Const Ending As String = ".chain.json"
    Public Const ItemsToken As String = "{items}"
    Public Const SampleFile As String = "pack-and-move" & Ending

    Friend Shared ReadOnly Readable As New JsonSerializerOptions() With {.WriteIndented = True, .Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping}

    ' A button's target as a file: a bare name lives in "chains" beside the settings, so it travels with them.
    Public Shared Function Resolve(settingsFolder As String, target As String) As String
        Dim clean = Environment.ExpandEnvironmentVariables(If(target, "").Trim().Trim(""""c))
        If clean.Length = 0 OrElse Path.IsPathRooted(clean) Then Return clean
        Return Path.Combine(settingsFolder, FolderName, clean)
    End Function

    ' A free file name in "chains" made of the chain's name.
    Public Shared Function NewFileName(settingsFolder As String, name As String) As String
        Dim bad = Path.GetInvalidFileNameChars()
        Dim stem = String.Concat(If(name, "").Trim().Select(Function(c) If(bad.Contains(c), "-"c, c))).Trim(" "c, "."c)
        If stem.Length = 0 Then stem = "chain"
        Dim candidate = stem & Ending
        Dim n = 2
        While File.Exists(Resolve(settingsFolder, candidate))
            candidate = stem & "-" & n.ToString(Globalization.CultureInfo.InvariantCulture) & Ending
            n += 1
        End While
        Return candidate
    End Function

    Public Shared Sub Save(file As String, definition As ChainDefinition)
        Dim dir = Path.GetDirectoryName(file)
        If Not String.IsNullOrEmpty(dir) Then Directory.CreateDirectory(dir)
        Try
            AtomicFile.WriteAllBytes(file, New UTF8Encoding(False).GetBytes(definition.ToJson()))
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            CommanderAppData.LogSaveFailure("ChainFiles", file, ex)
            Throw
        End Try
    End Sub

    ' The starter chain: the selection into a verified zip in this folder, the zip to the other panel's folder.
    Public Shared Function Sample() As ChainDefinition
        Dim chain As New ChainDefinition() With {.Name = "Pack and move"}
        chain.Steps.Add(New ChainStep("archive", ChainStep.Selection, "to {folder}\{name}.zip verify"))
        chain.Steps.Add(New ChainStep("move", 1, "{target} --yes --on-conflict keep"))
        Return chain
    End Function

    Public Shared Function ReadsItems(text As String) As Boolean
        Return text.Contains(ItemsToken, StringComparison.Ordinal)
    End Function

    Public Shared Function Uses(text As String, word As String) As Boolean
        Return text.Contains("{" & word & "}", StringComparison.Ordinal)
    End Function

    ' The chain's text with {folder}, {target} and {name} put into its step arguments, or Nothing when
    ' there is nothing to put in. A value's braces are doubled: FileDO reads them back as they were.
    Public Shared Function Fill(text As String, folder As String, target As String, name As String) As String
        If Not (Uses(text, "folder") OrElse Uses(text, "target") OrElse Uses(text, "name")) Then Return Nothing
        Dim root As JsonNode
        Try
            root = JsonNode.Parse(text)
        Catch
            Return Nothing
        End Try
        Dim steps = TryCast(TryCast(root, JsonObject)?("steps"), JsonArray)
        If steps Is Nothing Then Return Nothing
        For Each entry In steps.OfType(Of JsonObject)()
            Dim args = TryCast(entry("args"), JsonArray)
            If args Is Nothing Then Continue For
            For i = 0 To args.Count - 1
                Dim value = CStr(args(i))
                For Each pair In {Tuple.Create("folder", folder), Tuple.Create("target", target), Tuple.Create("name", name)}
                    Dim safe = If(pair.Item2, "").Replace("{", "{{").Replace("}", "}}")
                    ' "{folder}\x" in a drive's root must not double the backslash.
                    value = value.Replace("{" & pair.Item1 & "}\", safe.TrimEnd("\"c) & "\").Replace("{" & pair.Item1 & "}", safe)
                Next
                args(i) = JsonValue.Create(value)
            Next
        Next
        Return root.ToJsonString(Readable)
    End Function

    ' The {name} of a selection: its first item's name without the extension.
    Public Shared Function NameOfSelection(paths As IList(Of String)) As String
        Dim first = If(paths Is Nothing OrElse paths.Count = 0, "", paths(0).TrimEnd("\"c))
        Dim name = If(Directory.Exists(first), Path.GetFileName(first), Path.GetFileNameWithoutExtension(first))
        Return If(String.IsNullOrEmpty(name) OrElse name.Contains(":"c), "selection", name)
    End Function

    ' The steps FileDO's dry run says no undo will reverse (step, command, reason); Nothing when the
    ' answer is not FileDO's JSON.
    Public Shared Function ParseGaps(answer As String) As List(Of Tuple(Of Integer, String, String))
        Dim node = RunProcess.ParseAnswer(answer)
        If node Is Nothing Then Return Nothing
        Dim result As New List(Of Tuple(Of Integer, String, String))()
        Dim gaps = TryCast(TryCast(node("data"), JsonObject)?("notUndoable"), JsonArray)
        If gaps Is Nothing Then Return result
        For Each g In gaps
            result.Add(Tuple.Create(g("step").GetValue(Of Integer)(), CStr(g("command")), CStr(g("reason"))))
        Next
        Return result
    End Function
End Class
