Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' Clashes without questions in the middle, and the undo list (FILEDO-0419). A job never stops to ask "the file
' already exists". Settings picks one of three ways: copy everything else and show the clashes once at the end
' (the default), check first and show them before anything is written, or one fixed rule that never asks. The
' clash list window settles each clash (or all at once) and runs the settled list as one job; the failed items
' of a run are retried alone; the undo list shows the owner's own runs, with a switch for all of FileDO's runs.
' The engine side (decisions, clash and failed list files) is FILEDO-0414.

Public Enum ClashWay
    AtEnd
    CheckFirst
    FixedRule
End Enum

' What happens to one clashing item. Skip leaves the old file as it is; Replace sends the old copy to the
' Recycle Bin; Rename keeps both; Newer keeps whichever is newer.
Public Enum ClashDecision
    Skip
    Replace
    Rename
    Newer
End Enum

' One clash of the list: the item to copy again and what to do with it.
Public NotInheritable Class ClashItem
    Public Property Item As String = ""
    Public Property Decision As ClashDecision = ClashDecision.Skip
End Class

' One line of the undo list: a finished FileDO run that can be taken back.
Public NotInheritable Class UndoRow
    Public Property UndoRun As Long
    Public Property Origin As String = ""
    Public Property Text As String = ""
    Public Property Finished As DateTime?
End Class

Public Module ClashPlanner

    Public Const WaySetting As String = "jobs.clashWay"
    Public Const RuleSetting As String = "jobs.clashRule"

    Public Function WayOf(word As String) As ClashWay
        Select Case If(word, "").ToLowerInvariant()
            Case "first" : Return ClashWay.CheckFirst
            Case "fixed" : Return ClashWay.FixedRule
            Case Else : Return ClashWay.AtEnd
        End Select
    End Function

    Public Function WayWord(way As ClashWay) As String
        Select Case way
            Case ClashWay.CheckFirst : Return "first"
            Case ClashWay.FixedRule : Return "fixed"
            Case Else : Return "end"
        End Select
    End Function

    Public Function DecisionOf(word As String) As ClashDecision
        Select Case If(word, "").ToLowerInvariant()
            Case "replace" : Return ClashDecision.Replace
            Case "rename" : Return ClashDecision.Rename
            Case "newer" : Return ClashDecision.Newer
            Case Else : Return ClashDecision.Skip
        End Select
    End Function

    ' FileDO's --on-conflict word of a decision (skip = keep: the old file stays).
    Public Function ConflictWord(decision As ClashDecision) As String
        Select Case decision
            Case ClashDecision.Replace : Return "replace"
            Case ClashDecision.Rename : Return "rename"
            Case ClashDecision.Newer : Return "newer"
            Case Else : Return "keep"
        End Select
    End Function

    ' The fixed rule on a copy or move command: copy gains --on-conflict, move's "keep" becomes the rule.
    Public Sub ApplyRule(command As List(Of String), kind As RunKind, rule As ClashDecision)
        If command Is Nothing OrElse (kind <> RunKind.Copy AndAlso kind <> RunKind.Move) Then Return
        Dim word = ConflictWord(rule)
        Dim at = command.FindIndex(Function(a) String.Equals(a, "--on-conflict", StringComparison.OrdinalIgnoreCase))
        If at >= 0 AndAlso at + 1 < command.Count Then
            command(at + 1) = word
        Else
            command.AddRange({"--on-conflict", word})
        End If
    End Sub

    ' The source items whose destination already exists. For a folder merged into an existing destination
    ' folder, each clashing file inside it is listed separately so non-clashing files inside the folder are
    ' kept and transferred normally instead of being skipped or overwritten together with the clash.
    Public Function ClashingItems(plan As RunPlan) As List(Of String)
        Dim result As New List(Of String)()
        If plan Is Nothing OrElse String.IsNullOrEmpty(plan.Destination) Then Return result
        RunPlanner.FindClashes(plan)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        ' FILEDO-1986: looked up, not compared pair by pair: the clashes as a set, and under each folder above them.
        Dim clashed As New HashSet(Of String)(plan.Clashes, StringComparer.OrdinalIgnoreCase)
        Dim under As New Dictionary(Of String, List(Of String))(StringComparer.OrdinalIgnoreCase)
        Dim top = plan.Destination.TrimEnd("\"c).Length
        For Each c In plan.Clashes
            Dim above = Path.GetDirectoryName(c)
            While Not String.IsNullOrEmpty(above) AndAlso above.TrimEnd("\"c).Length >= top
                Dim key = above.TrimEnd("\"c)
                Dim held As List(Of String) = Nothing
                If Not under.TryGetValue(key, held) Then
                    held = New List(Of String)()
                    under(key) = held
                End If
                held.Add(c)
                above = Path.GetDirectoryName(above)
            End While
        Next
        For Each s In plan.Sources
            Dim normSrc = s.TrimEnd("\"c, "/"c)
            Dim target = RunPlanner.CopyTarget(plan, normSrc)
            If String.IsNullOrEmpty(target) Then Continue For
            Dim targetPrefix = target.TrimEnd("\"c) & "\"
            Dim inside As List(Of String) = Nothing
            If clashed.Contains(target) Then
                If seen.Add(s) Then result.Add(s)
            ElseIf under.TryGetValue(target.TrimEnd("\"c), inside) Then
                For Each c In inside
                    Dim nested = Path.Combine(normSrc, c.Substring(targetPrefix.Length))
                    If seen.Add(nested) Then result.Add(nested)
                Next
            End If
        Next
        Return result
    End Function

    ' Where a settled item lands: with keep-tree on, the item's path relative to
    ' the base under destination; else top-level items (or items with no
    ' matching source folder) go directly into destination, and a file from
    ' inside a top-level source folder goes into its matching subfolder.
    Private Function DestinationForItem(item As String, destination As String, sources As IEnumerable(Of String),
                                        Optional keepTree As Boolean = False, Optional baseRoot As String = "") As String
        If String.IsNullOrEmpty(item) OrElse String.IsNullOrEmpty(destination) Then Return destination
        If keepTree Then
            Dim base = If(String.IsNullOrEmpty(baseRoot), RunPlanner.CommonRoot(sources), baseRoot)
            If String.IsNullOrEmpty(base) Then Return destination
            Dim rel As String
            Try
                rel = Path.GetRelativePath(base, item.TrimEnd("\"c, "/"c))
            Catch
                Return destination
            End Try
            If rel = "." OrElse rel = ".." OrElse rel.StartsWith(".." & Path.DirectorySeparatorChar, StringComparison.Ordinal) Then Return destination
            Dim relDir = Path.GetDirectoryName(rel)
            Return If(String.IsNullOrEmpty(relDir), destination, Path.Combine(destination, relDir))
        End If
        If sources Is Nothing Then Return destination
        Dim normItem = item.TrimEnd("\"c, "/"c)
        For Each s In sources
            Dim normSrc = s.TrimEnd("\"c, "/"c)
            If String.Equals(normItem, normSrc, StringComparison.OrdinalIgnoreCase) Then Return destination
            Dim prefix = normSrc & "\"
            If normItem.StartsWith(prefix, StringComparison.OrdinalIgnoreCase) Then
                Dim rel = normItem.Substring(prefix.Length)
                Dim relDir = Path.GetDirectoryName(rel)
                Dim topTarget = Path.Combine(destination, Path.GetFileName(normSrc))
                Return If(String.IsNullOrEmpty(relDir), topTarget, Path.Combine(topTarget, relDir))
            End If
        Next
        Return destination
    End Function

    ' The items of a list file (FILEDO-0413 format: one path per line).
    Public Function ReadList(listFile As String) As List(Of String)
        If String.IsNullOrEmpty(listFile) OrElse Not File.Exists(listFile) Then Return New List(Of String)()
        Return File.ReadAllLines(listFile, Encoding.UTF8).Select(Function(l) l.Trim()).Where(Function(l) l <> "").ToList()
    End Function

    ' The settled list as one job: one copy (or move) step per decision, skipped items left out. Nothing when
    ' every item is skipped. One step runs as itself; more go as one chain file beside listBase.
    Public Function SettledCommand(items As IEnumerable(Of ClashItem), destination As String, move As Boolean, listBase As String,
                                   Optional way As CopyWay = CopyWay.Smart,
                                   Optional sources As IEnumerable(Of String) = Nothing) As List(Of String)
        Return AsCommand(SettledSteps(items, destination, move, listBase, way, sources), listBase & ".chain.json")
    End Function

    ' One step per decision and target folder of the settled list (skipped items left out).
    ' Copy steps keep the chosen copy mode (Safe -> safecopy, Verified -> --verified).
    Public Function SettledSteps(items As IEnumerable(Of ClashItem), destination As String, move As Boolean, listBase As String,
                                 Optional way As CopyWay = CopyWay.Smart,
                                 Optional sources As IEnumerable(Of String) = Nothing,
                                 Optional keepTree As Boolean = False, Optional baseRoot As String = "") As List(Of List(Of String))
        Dim steps As New List(Of List(Of String))()
        Dim seenByDecision As New Dictionary(Of ClashDecision, Integer)()
        Dim grouped = items.Where(Function(i) i.Decision <> ClashDecision.Skip).
                            GroupBy(Function(i) New With {
                                Key .Decision = i.Decision,
                                Key .Target = DestinationForItem(i.Item, destination, sources, keepTree, baseRoot)})
        For Each group In grouped
            Dim seen = 0
            seenByDecision.TryGetValue(group.Key.Decision, seen)
            seenByDecision(group.Key.Decision) = seen + 1
            Dim listFile = listBase & "." & ConflictWord(group.Key.Decision) &
                           If(seen = 0, "", "." & (seen + 1).ToString(CultureInfo.InvariantCulture)) & ".txt"
            JobPlanner.WriteList(listFile, group.Select(Function(i) i.Item))
            Dim stepArgs As List(Of String)
            If move Then
                stepArgs = New List(Of String) From {"move", "--items-from", listFile, "to", group.Key.Target, "--yes", "--on-conflict", ConflictWord(group.Key.Decision)}
            Else
                stepArgs = New List(Of String) From {If(way = CopyWay.Safe, "safecopy", "copy"), "--items-from", listFile, group.Key.Target, "--on-conflict", ConflictWord(group.Key.Decision)}
                If way = CopyWay.Verified Then stepArgs.Add("--verified")
            End If
            steps.Add(stepArgs)
        Next
        Return steps
    End Function

    ' Steps as one job: none = Nothing, one as itself, more as one chain file that goes on past a failed step.
    Public Function AsCommand(steps As List(Of List(Of String)), chainFile As String) As List(Of String)
        If steps Is Nothing OrElse steps.Count = 0 Then Return Nothing
        If steps.Count = 1 Then Return steps(0)
        Dim list As New JsonArray()
        For Each s In steps
            Dim args As New JsonArray()
            For Each a In s
                args.Add(JsonValue.Create(a))
            Next
            list.Add(New JsonObject() From {{"args", args}})
        Next
        Directory.CreateDirectory(Path.GetDirectoryName(chainFile))
        Dim root As New JsonObject() From {{"continueOnError", JsonValue.Create(True)}, {"steps", list}}
        File.WriteAllText(chainFile, root.ToJsonString(), New UTF8Encoding(False))
        Return New List(Of String) From {"chain", "--file", chainFile}
    End Function

    ' FILEDO-0751: the tree flags of a handed copy command, so a redo or a
    ' retry repeats the tree instead of flattening it.
    Public Function KeepTreeOfArgs(args As IList(Of String)) As Tuple(Of Boolean, String)
        Dim keep = False
        Dim base = ""
        If args Is Nothing Then Return Tuple.Create(keep, base)
        Dim i = 0
        While i < args.Count
            Dim a = args(i)
            If String.Equals(a, "--keep-tree", StringComparison.OrdinalIgnoreCase) Then
                keep = True
            ElseIf a.StartsWith("--base-root=", StringComparison.OrdinalIgnoreCase) Then
                base = a.Substring("--base-root=".Length)
            ElseIf String.Equals(a, "--base-root", StringComparison.OrdinalIgnoreCase) Then
                If i + 1 < args.Count Then base = args(i + 1)
                i += 1
            End If
            i += 1
        End While
        Return Tuple.Create(keep, base)
    End Function

    ' "Retry the failed items only": the run's own verb on its failed list, to the same destination.
    Public Function RetryCommand(args As IList(Of String), failedList As String) As List(Of String)
        Dim destination = DestinationOf(args)
        If String.IsNullOrEmpty(destination) OrElse String.IsNullOrEmpty(failedList) Then Return Nothing
        Dim verb = PrimaryVerb(args)
        If String.Equals(verb, "move", StringComparison.OrdinalIgnoreCase) Then
            Return New List(Of String) From {"move", "--items-from", failedList, "to", destination, "--yes", "--on-conflict", "keep"}
        End If
        If Not verb.EndsWith("copy", StringComparison.OrdinalIgnoreCase) Then verb = "copy"
        Dim out = New List(Of String) From {verb, "--items-from", failedList, destination}
        Dim tree = KeepTreeOfArgs(args)
        If tree.Item1 Then
            out.Add("--keep-tree")
            If tree.Item2 <> "" Then out.AddRange({"--base-root", tree.Item2})
        End If
        Return out
    End Function

    ' True when a command (or any step in its chain file) is a move.
    Public Function IsMove(args As IList(Of String)) As Boolean
        Return String.Equals(PrimaryVerb(args), "move", StringComparison.OrdinalIgnoreCase)
    End Function

    Private Function PrimaryVerb(args As IList(Of String)) As String
        If args Is Nothing OrElse args.Count = 0 Then Return "copy"
        If String.Equals(args(0), "chain", StringComparison.OrdinalIgnoreCase) Then
            For Each s In ChainSteps(args)
                If s.Count > 0 AndAlso Not String.Equals(s(0), "mkdir", StringComparison.OrdinalIgnoreCase) Then Return s(0)
            Next
        End If
        Return args(0)
    End Function

    Private Function ChainSteps(args As IList(Of String)) As List(Of List(Of String))
        Dim result As New List(Of List(Of String))()
        If args Is Nothing OrElse args.Count < 3 OrElse Not String.Equals(args(0), "chain", StringComparison.OrdinalIgnoreCase) Then Return result
        Dim chainFile = ""
        For i = 1 To args.Count - 2
            If String.Equals(args(i), "--file", StringComparison.OrdinalIgnoreCase) Then
                chainFile = args(i + 1)
                Exit For
            End If
        Next
        If String.IsNullOrEmpty(chainFile) OrElse Not File.Exists(chainFile) Then Return result
        Try
            Dim root = JsonNode.Parse(File.ReadAllText(chainFile))?.AsObject()
            Dim stepsNode = root?("steps")?.AsArray()
            If stepsNode Is Nothing Then Return result
            For Each item In stepsNode
                Dim argsNode = item?("args")?.AsArray()
                If argsNode Is Nothing Then Continue For
                Dim stepArgs As New List(Of String)()
                For Each a In argsNode
                    Dim v = a?.GetValue(Of String)()
                    If v IsNot Nothing Then stepArgs.Add(v)
                Next
                If stepArgs.Count > 0 Then result.Add(stepArgs)
            Next
        Catch
        End Try
        Return result
    End Function

    ' The destination of a list job ("copy --items-from <list> <dst>", "move --items-from <list> to <dst>", or a chain file).
    Public Function DestinationOf(args As IList(Of String)) As String
        If args Is Nothing Then Return ""
        If args.Count > 0 AndAlso String.Equals(args(0), "chain", StringComparison.OrdinalIgnoreCase) Then
            For Each s In ChainSteps(args)
                If s.Count > 0 AndAlso String.Equals(s(0), "mkdir", StringComparison.OrdinalIgnoreCase) Then Continue For
                Dim dst = DestinationOf(s)
                If dst <> "" Then Return dst
            Next
            Return ""
        End If
        Dim at = -1
        For i = 0 To args.Count - 1
            If String.Equals(args(i), "--items-from", StringComparison.OrdinalIgnoreCase) Then at = i
        Next
        If at < 0 OrElse at + 2 >= args.Count Then Return ""
        Dim i2 = at + 2
        If String.Equals(args(i2), "to", StringComparison.OrdinalIgnoreCase) Then i2 += 1
        If i2 >= args.Count OrElse args(i2).StartsWith("-", StringComparison.Ordinal) Then Return ""
        Return args(i2)
    End Function

    Private ReadOnly UndoValueFlags As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        "--items-from", "--on-conflict", "--base-root", "--file", "--date", "--events", "--stop-file",
        "--origin", "--run-id", "--limit", "-n", "--filter", "--include", "--exclude", "--log",
        "--out", "--plan-out", "--format", "--profile", "--queue", "--place"
    }

    Private Function IsUndoVerb(job As StripJob) As Boolean
        If job Is Nothing Then Return False
        Dim v = If(job.Verb, "").Trim().ToLowerInvariant()
        If v = "undo" OrElse v = "undo-list" Then Return True
        If v = "" AndAlso job.Args.Count > 0 Then
            Dim first = If(job.Args(0), "").Trim().ToLowerInvariant()
            If first = "undo" OrElse first = "undo-list" Then Return True
        End If
        Return False
    End Function

    Private Function UndoneTargetOf(job As StripJob) As Long
        If job Is Nothing OrElse Not IsUndoVerb(job) OrElse Not job.Ended OrElse job.State <> StripState.Done Then Return 0
        If job.UndoRun > 0 Then Return job.UndoRun
        For Each a In job.Args
            If String.IsNullOrWhiteSpace(a) OrElse a.StartsWith("-", StringComparison.Ordinal) Then Continue For
            If String.Equals(a, "undo", StringComparison.OrdinalIgnoreCase) Then Continue For
            Dim id As Long
            If Long.TryParse(a, NumberStyles.Integer, CultureInfo.InvariantCulture, id) AndAlso id > 0 Then Return id
        Next
        Return 0
    End Function

    Private Function LeafName(p As String) As String
        If String.IsNullOrEmpty(p) Then Return ""
        Dim trimmed = p.TrimEnd("\"c, "/"c)
        Dim name = Path.GetFileName(trimmed)
        Return If(String.IsNullOrEmpty(name), p, name)
    End Function

    Private Function SameParentDir(sourcePath As String, destPath As String) As Boolean
        Try
            Dim srcDir = Path.GetDirectoryName(Path.GetFullPath(sourcePath.TrimEnd("\"c, "/"c)))
            Dim dstDir = Path.GetDirectoryName(Path.GetFullPath(destPath.TrimEnd("\"c, "/"c)))
            Return Not String.IsNullOrEmpty(srcDir) AndAlso String.Equals(srcDir, dstDir, StringComparison.OrdinalIgnoreCase)
        Catch
            Return False
        End Try
    End Function

    Private Function FormatItemCount(count As Long, lang As String) As String
        Return String.Format(CultureInfo.CurrentCulture,
                             CommanderText.T("run.items." & CommanderText.PluralForm(count, lang), lang), count)
    End Function

    Private Function FormatLocalized(key As String, lang As String, ParamArray args As Object()) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T(key, lang), args)
    End Function

    Private Function FormatRunRecordForUndo(record As RunRecord, lang As String) As String
        Dim items = If(record.Items <= 1 AndAlso Not String.IsNullOrEmpty(record.FirstItem),
                       LeafName(record.FirstItem),
                       If(record.Items > 0, FormatItemCount(record.Items, lang), CommanderText.T("undoList.items", lang)))
        Dim dest = DevicePlace.DisplayPath(If(record.Destination, ""), lang)
        Select Case record.Kind
            Case RunKind.Copy : Return FormatLocalized("run.copy", lang, items, dest)
            Case RunKind.Move : Return FormatLocalized("run.move", lang, items, dest)
            Case RunKind.Delete : Return FormatLocalized("run.delete", lang, items)
            Case RunKind.DeleteNow : Return FormatLocalized("run.deleteNow", lang, items)
            Case RunKind.NewFolder : Return FormatLocalized("run.newFolder", lang, dest)
            Case RunKind.Rename : Return FormatLocalized("run.rename", lang, items, LeafName(dest))
            Case RunKind.CopyAs : Return FormatLocalized("run.copyAs", lang, items, LeafName(dest))
            Case RunKind.Attributes : Return FormatLocalized("run.attributes", lang, items)
            Case RunKind.Bak : Return FormatLocalized("run.bak", lang, items)
            Case RunKind.Dates : Return FormatLocalized("run.dates", lang, items)
            Case RunKind.Extract : Return FormatLocalized("arc.run.extract", lang, items, dest)
            Case RunKind.AddToArchive : Return FormatLocalized("arc.run.add", lang, items, dest)
            Case RunKind.Pack : Return FormatLocalized("arc.run.pack", lang, items, LeafName(dest))
            Case RunKind.PackMove : Return FormatLocalized("arc.run.packMove", lang, items, LeafName(dest))
            Case RunKind.Unpack : Return FormatLocalized("arc.run.unpack", lang, items, dest)
            Case RunKind.TestArchive : Return FormatLocalized("arc.run.test", lang, items)
            Case Else : Return ""
        End Select
    End Function

    ' Plain-language description of an undoable run: never leaks raw CLI flags or internal AppData list paths.
    Public Function FormatUndoText(job As StripJob, Optional record As RunRecord = Nothing, Optional lang As String = "en") As String
        If record IsNot Nothing AndAlso record.Kind <> RunKind.Command Then
            Dim fromRecord = FormatRunRecordForUndo(record, lang)
            If fromRecord <> "" Then Return fromRecord
        End If
        If job Is Nothing Then Return ""

        Dim verb = If(job.Verb, "").Trim().ToLowerInvariant()
        Dim args As IList(Of String) = job.Args
        If verb = "" AndAlso args.Count > 0 AndAlso Not args(0).StartsWith("-", StringComparison.Ordinal) AndAlso Not JobFeed.LooksLikePath(args(0)) Then
            verb = args(0).Trim().ToLowerInvariant()
        End If

        If verb = "chain" Then
            Dim chainArgs As IList(Of String) = args
            If chainArgs.Count = 0 OrElse Not String.Equals(chainArgs(0), "chain", StringComparison.OrdinalIgnoreCase) Then
                Dim withVerb As New List(Of String) From {"chain"}
                withVerb.AddRange(chainArgs)
                chainArgs = withVerb
            End If
            Dim primary = ChainSteps(chainArgs).FirstOrDefault(Function(s) s.Count > 0 AndAlso Not String.Equals(s(0), "mkdir", StringComparison.OrdinalIgnoreCase))
            If primary Is Nothing Then Return CommanderText.T("chain.title", lang)
            verb = primary(0).Trim().ToLowerInvariant()
            args = primary
        End If

        Dim itemsFrom = ""
        Dim isPermanent = False
        Dim positional As New List(Of String)()
        Dim i = 0
        While i < args.Count
            Dim a = If(args(i), "")
            If i = 0 AndAlso verb <> "" AndAlso String.Equals(a, verb, StringComparison.OrdinalIgnoreCase) Then
                i += 1
                Continue While
            End If
            If String.Equals(a, "nohist", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(a, "no_history", StringComparison.OrdinalIgnoreCase) Then
                i += 1
                Continue While
            End If
            If a.StartsWith("-", StringComparison.Ordinal) Then
                If String.Equals(a, "--permanent", StringComparison.OrdinalIgnoreCase) Then
                    isPermanent = True
                ElseIf a.StartsWith("--items-from=", StringComparison.OrdinalIgnoreCase) Then
                    itemsFrom = a.Substring("--items-from=".Length)
                ElseIf String.Equals(a, "--items-from", StringComparison.OrdinalIgnoreCase) Then
                    If i + 1 < args.Count Then itemsFrom = args(i + 1)
                    i += 1
                ElseIf UndoValueFlags.Contains(a) Then
                    i += 1
                End If
                i += 1
                Continue While
            End If
            If a <> "" Then positional.Add(a)
            i += 1
        End While

        Dim sources As New List(Of String)()
        Dim destination = ""
        If verb = "move" Then
            Dim toIdx = positional.FindIndex(Function(p) String.Equals(p, "to", StringComparison.OrdinalIgnoreCase))
            If toIdx >= 0 Then
                sources.AddRange(positional.Take(toIdx))
                If toIdx + 1 < positional.Count Then destination = positional(toIdx + 1)
            ElseIf itemsFrom <> "" Then
                destination = If(positional.FirstOrDefault(), "")
            ElseIf positional.Count >= 2 Then
                sources.AddRange(positional.Take(positional.Count - 1))
                destination = positional(positional.Count - 1)
            Else
                sources.AddRange(positional)
            End If
        ElseIf JobFeed.TwoPathVerbs.Contains(verb) Then
            If itemsFrom <> "" Then
                destination = If(positional.FirstOrDefault(Function(p) Not String.Equals(p, "to", StringComparison.OrdinalIgnoreCase)), "")
            ElseIf positional.Count >= 2 Then
                Dim toIdx = positional.FindIndex(Function(p) String.Equals(p, "to", StringComparison.OrdinalIgnoreCase))
                If toIdx >= 0 AndAlso toIdx + 1 < positional.Count Then
                    sources.AddRange(positional.Take(toIdx))
                    destination = positional(toIdx + 1)
                Else
                    sources.AddRange(positional.Take(positional.Count - 1))
                    destination = positional(positional.Count - 1)
                End If
            Else
                sources.AddRange(positional)
            End If
        ElseIf verb = "mkdir" Then
            destination = If(positional.FirstOrDefault(), "")
        Else
            sources.AddRange(positional.Where(AddressOf JobFeed.LooksLikePath))
        End If

        Dim itemsText As String
        If sources.Count = 1 Then
            itemsText = LeafName(sources(0))
        ElseIf sources.Count > 1 Then
            itemsText = FormatItemCount(sources.Count, lang)
        ElseIf itemsFrom <> "" Then
            Dim listed = ReadList(itemsFrom)
            If listed.Count = 1 Then
                itemsText = LeafName(listed(0))
            ElseIf listed.Count > 1 Then
                itemsText = FormatItemCount(listed.Count, lang)
            ElseIf job.TotalItems > 0 Then
                itemsText = FormatItemCount(job.TotalItems, lang)
            Else
                itemsText = CommanderText.T("undoList.items", lang)
            End If
        ElseIf job.TotalItems > 0 Then
            itemsText = FormatItemCount(job.TotalItems, lang)
        Else
            itemsText = CommanderText.T("undoList.items", lang)
        End If

        Dim displayDest = DevicePlace.DisplayPath(destination, lang)
        Select Case verb
            Case "copy", "fastcopy", "synccopy", "balanced", "maxcopy", "smartcopy", "safecopy"
                If displayDest <> "" Then Return DevicePlace.SanitizeText(FormatLocalized("run.copy", lang, itemsText, displayDest), lang)
                Return DevicePlace.SanitizeText(verb & " " & itemsText, lang)
            Case "move"
                If sources.Count = 1 AndAlso destination <> "" AndAlso SameParentDir(sources(0), destination) Then
                    Return DevicePlace.SanitizeText(FormatLocalized("run.rename", lang, itemsText, LeafName(destination)), lang)
                End If
                If displayDest <> "" Then Return DevicePlace.SanitizeText(FormatLocalized("run.move", lang, itemsText, displayDest), lang)
                Return DevicePlace.SanitizeText(verb & " " & itemsText, lang)
            Case "delete"
                Return DevicePlace.SanitizeText(FormatLocalized(If(isPermanent, "run.deleteNow", "run.delete"), lang, itemsText), lang)
            Case "mkdir"
                Return DevicePlace.SanitizeText(FormatLocalized("run.newFolder", lang, If(displayDest <> "", displayDest, itemsText)), lang)
            Case "attrib"
                Return DevicePlace.SanitizeText(FormatLocalized("run.attributes", lang, itemsText), lang)
            Case "touch"
                Return DevicePlace.SanitizeText(FormatLocalized("run.dates", lang, itemsText), lang)
            Case Else
                Dim head = If(verb <> "", verb, job.RunId)
                If displayDest <> "" Then Return DevicePlace.SanitizeText(head & " " & itemsText & " -> " & displayDest, lang)
                If sources.Count > 0 OrElse itemsFrom <> "" OrElse job.TotalItems > 0 Then Return DevicePlace.SanitizeText(head & " " & itemsText, lang)
                Return DevicePlace.SanitizeText(head, lang)
        End Select
    End Function

    ' The undo list: finished undoable runs not yet undone, the owner's own unless all are asked for; newest first.
    Public Function UndoRows(jobs As IEnumerable(Of StripJob), showAll As Boolean,
                             Optional records As IEnumerable(Of RunRecord) = Nothing,
                             Optional lang As String = "en") As List(Of UndoRow)
        Dim jobList = If(jobs, Enumerable.Empty(Of StripJob)()).ToList()
        Dim recordList = If(records, Enumerable.Empty(Of RunRecord)()).ToList()

        Dim undoneRuns As New HashSet(Of Long)()
        For Each j In jobList
            Dim target = UndoneTargetOf(j)
            If target > 0 Then undoneRuns.Add(target)
        Next
        For Each r In recordList
            If r Is Nothing Then Continue For
            If r.FileDoRun > 0 AndAlso String.Equals(r.State, "undone", StringComparison.OrdinalIgnoreCase) Then
                undoneRuns.Add(r.FileDoRun)
            End If
            If r.Kind = RunKind.Undo AndAlso String.Equals(r.State, "done", StringComparison.OrdinalIgnoreCase) AndAlso r.UndoOf > 0 Then
                undoneRuns.Add(r.UndoOf)
            End If
        Next

        Dim byHostId As New Dictionary(Of String, RunRecord)(StringComparer.OrdinalIgnoreCase)
        Dim byUndoRun As New Dictionary(Of Long, RunRecord)()
        For Each r In recordList
            If r Is Nothing OrElse r.Kind = RunKind.Undo Then Continue For
            If Not String.IsNullOrEmpty(r.HostRunId) Then byHostId(r.HostRunId) = r
            If r.FileDoRun > 0 Then byUndoRun(r.FileDoRun) = r
        Next

        Dim result As New List(Of UndoRow)()
        Dim seenRuns As New HashSet(Of Long)()
        For Each j In jobList.Where(Function(x) x.Ended AndAlso x.UndoRun > 0 AndAlso Not IsUndoVerb(x) AndAlso
                                                Not undoneRuns.Contains(x.UndoRun) AndAlso
                                                (showAll OrElse String.Equals(x.Origin, "owner", StringComparison.OrdinalIgnoreCase) OrElse x.Origin = "")).
                              OrderByDescending(Function(x) x.FinishedAt.GetValueOrDefault())
            If Not seenRuns.Add(j.UndoRun) Then Continue For
            Dim matched As RunRecord = Nothing
            If Not String.IsNullOrEmpty(j.RunId) Then byHostId.TryGetValue(j.RunId, matched)
            If matched Is Nothing Then byUndoRun.TryGetValue(j.UndoRun, matched)
            result.Add(New UndoRow() With {
                .UndoRun = j.UndoRun,
                .Origin = j.Origin,
                .Finished = j.FinishedAt,
                .Text = FormatUndoText(j, matched, lang)
            })
        Next
        Return result
    End Function
End Module

' The clash list: each clash settled one by one or all at once; OK hands back the settled list.
Public NotInheritable Class ClashListWindow

    Public Shared Function Ask(owner As Window, items As IList(Of String), lang As String, role As Func(Of String, Brush),
                               Optional fallback As ClashDecision = ClashDecision.Skip,
                               Optional destination As String = "") As List(Of ClashItem)
        Dim readResult As Func(Of List(Of ClashItem)) = Nothing
        Dim w = Build(owner, items, lang, role, readResult, fallback, destination)
        If w.ShowDialog() <> True Then Return Nothing
        Return readResult()
    End Function

    Friend Shared Function Build(owner As Window, items As IList(Of String), lang As String, role As Func(Of String, Brush),
                                 ByRef readResult As Func(Of List(Of ClashItem)),
                                 Optional fallback As ClashDecision = ClashDecision.Skip,
                                 Optional destination As String = "") As Window
        Dim T = Function(k As String) CommanderText.T(k, lang)
        Dim decisions = {ClashDecision.Replace, ClashDecision.Skip, ClashDecision.Rename, ClashDecision.Newer}
        Dim decisionLabels = decisions.Select(Function(d) T("clash." & ConflictWord(d))).ToArray()
        Dim rows = items.Select(Function(i) New ClashRow(i, fallback, BuildDetail(i, destination), decisions, decisionLabels, lang)).ToList()
        Dim w = MakeWindow(T("clash.title"), role)
        w.Owner = owner
        If owner IsNot Nothing Then w.FontFamily = owner.FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(900, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(560, SystemParameters.WorkArea.Height * 0.6)
        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim ok = MakeButton(T("clash.run"), role)
        ok.IsDefault = True
        Dim cancel = MakeButton(T("adv.cancel"), role)
        cancel.IsCancel = True
        AutomationProperties.SetAutomationId(ok, "help:clash-run")
        Dim bottom = ButtonRow(ok, cancel)
        bottom.Children.Insert(0, CommanderHelp.DialogHelp(w, CommanderHelpContent.Clashes, lang, role))
        DockPanel.SetDock(bottom, Dock.Bottom)
        layout.Children.Add(bottom)
        If Not String.IsNullOrEmpty(destination) Then
            Dim destLine As New TextBlock() With {.Text = DevicePlace.DisplayPath(destination, lang),
                                                  .Foreground = role("TextSecondary"),
                                                  .Margin = New Thickness(0, 0, 0, 6),
                                                  .TextTrimming = TextTrimming.CharacterEllipsis}
            DockPanel.SetDock(destLine, Dock.Top)
            layout.Children.Add(destLine)
        End If
        Dim allRow As New StackPanel() With {.Orientation = Orientation.Horizontal, .Margin = New Thickness(0, 0, 0, 8)}
        allRow.Children.Add(New TextBlock() With {.Text = T("clash.forAll"), .VerticalAlignment = VerticalAlignment.Center, .Foreground = role("TextPrimary")})
        AutomationProperties.SetAutomationId(allRow, "help:clash-all")
        For i = 0 To decisions.Length - 1
            Dim idx = i
            Dim b = MakeButton(decisionLabels(idx), role)
            AddHandler b.Click, Sub()
                                    For Each r In rows
                                        r.DecisionIndex = idx
                                    Next
                                End Sub
            allRow.Children.Add(b)
        Next
        DockPanel.SetDock(allRow, Dock.Top)
        layout.Children.Add(allRow)
        Dim list = CreateListBox(rows, decisionLabels, role)

        layout.Children.Add(list)
        w.Content = layout
        AddHandler ok.Click, Sub() w.DialogResult = True
        AddHandler w.Loaded, Sub() If rows.Count > 0 Then list.Focus() Else ok.Focus()
        readResult = Function() rows.Select(Function(r) New ClashItem() With {.Item = r.Item, .Decision = r.Decision}).ToList()
        Return w
    End Function

    Friend Shared Function CreateListBox(itemsSource As IEnumerable, decisionLabels As String(), role As Func(Of String, Brush)) As ListBox
        Dim list As New ListBox() With {
            .ItemsSource = itemsSource,
            .Background = Brushes.Transparent,
            .BorderThickness = New Thickness(0),
            .HorizontalContentAlignment = HorizontalAlignment.Stretch
        }
        VirtualizingPanel.SetIsVirtualizing(list, True)
        VirtualizingPanel.SetVirtualizationMode(list, VirtualizationMode.Recycling)
        ScrollViewer.SetHorizontalScrollBarVisibility(list, ScrollBarVisibility.Disabled)

        Dim rowFactory As New FrameworkElementFactory(GetType(DockPanel))
        rowFactory.SetValue(DockPanel.MarginProperty, New Thickness(0, 2, 0, 2))
        Dim comboFactory As New FrameworkElementFactory(GetType(ComboBox))
        comboFactory.SetValue(ComboBox.MinWidthProperty, 160.0)
        comboFactory.SetValue(ComboBox.MarginProperty, New Thickness(8, 0, 0, 0))
        comboFactory.SetValue(ComboBox.VerticalAlignmentProperty, VerticalAlignment.Center)
        comboFactory.SetValue(DockPanel.DockProperty, Dock.Right)
        comboFactory.SetValue(ItemsControl.ItemsSourceProperty, decisionLabels)
        comboFactory.SetBinding(Selector.SelectedIndexProperty, New Binding("DecisionIndex") With {.Mode = BindingMode.TwoWay})
        comboFactory.SetBinding(AutomationProperties.NameProperty, New Binding("DisplayItem"))
        comboFactory.SetValue(AutomationProperties.AutomationIdProperty, "help:clash-each")
        rowFactory.AppendChild(comboFactory)

        Dim textStackFactory As New FrameworkElementFactory(GetType(StackPanel))
        Dim itemFactory As New FrameworkElementFactory(GetType(TextBlock))
        itemFactory.SetBinding(TextBlock.TextProperty, New Binding("DisplayItem"))
        itemFactory.SetValue(TextBlock.TextTrimmingProperty, TextTrimming.CharacterEllipsis)
        itemFactory.SetValue(TextBlock.ForegroundProperty, role("TextPrimary"))
        textStackFactory.AppendChild(itemFactory)

        Dim detailFactory As New FrameworkElementFactory(GetType(TextBlock))
        detailFactory.SetBinding(TextBlock.TextProperty, New Binding("Detail"))
        detailFactory.SetValue(TextBlock.TextTrimmingProperty, TextTrimming.CharacterEllipsis)
        detailFactory.SetValue(TextBlock.ForegroundProperty, role("TextSecondary"))
        detailFactory.SetValue(TextBlock.FontSizeProperty, 11.0)
        textStackFactory.AppendChild(detailFactory)

        rowFactory.AppendChild(textStackFactory)
        list.ItemTemplate = New DataTemplate() With {.VisualTree = rowFactory}
        Return list
    End Function

    Friend Shared Function BuildDetail(srcPath As String, destination As String) As String
        If DevicePlace.IsPlacePath(srcPath) OrElse DevicePlace.IsPlacePath(destination) Then Return ""
        Dim parts As New List(Of String)()
        Try
            If File.Exists(srcPath) Then
                Dim fi As New FileInfo(srcPath)
                parts.Add(FormatSize(fi.Length) & "  " & fi.LastWriteTime.ToString("g", CultureInfo.CurrentCulture))
            End If
            If Not String.IsNullOrEmpty(destination) Then
                Dim dstPath = Path.Combine(destination, Path.GetFileName(srcPath))
                If File.Exists(dstPath) Then
                    Dim dfi As New FileInfo(dstPath)
                    parts.Add("-> " & FormatSize(dfi.Length) & "  " & dfi.LastWriteTime.ToString("g", CultureInfo.CurrentCulture))
                End If
            End If
        Catch
        End Try
        Return String.Join("  ", parts)
    End Function

    Private Shared Function FormatSize(bytes As Long) As String
        If bytes < 1024 Then Return bytes.ToString(CultureInfo.CurrentCulture) & " B"
        If bytes < 1048576 Then Return (bytes / 1024.0).ToString("0.#", CultureInfo.CurrentCulture) & " KB"
        If bytes < 1073741824 Then Return (bytes / 1048576.0).ToString("0.#", CultureInfo.CurrentCulture) & " MB"
        Return (bytes / 1073741824.0).ToString("0.##", CultureInfo.CurrentCulture) & " GB"
    End Function

    Private NotInheritable Class ClashRow
        Implements ComponentModel.INotifyPropertyChanged

        Public Event PropertyChanged As ComponentModel.PropertyChangedEventHandler Implements ComponentModel.INotifyPropertyChanged.PropertyChanged

        Private ReadOnly _decisions As ClashDecision()
        Private _decisionIndex As Integer

        Public ReadOnly Property Item As String
        Public ReadOnly Property DisplayItem As String
        Public ReadOnly Property Detail As String

        ' What a screen reader says for the row.
        Public Overrides Function ToString() As String
            Return DisplayItem
        End Function

        Public Property DecisionIndex As Integer
            Get
                Return _decisionIndex
            End Get
            Set(value As Integer)
                Dim clamped = Math.Max(0, Math.Min(_decisions.Length - 1, value))
                If _decisionIndex = clamped Then Return
                _decisionIndex = clamped
                RaiseEvent PropertyChanged(Me, New ComponentModel.PropertyChangedEventArgs(NameOf(DecisionIndex)))
            End Set
        End Property

        Public ReadOnly Property Decision As ClashDecision
            Get
                Return _decisions(_decisionIndex)
            End Get
        End Property

        Public Sub New(item As String, fallback As ClashDecision, detail As String, decisions As ClashDecision(), labels As String(),
                       Optional lang As String = Nothing)
            Me.Item = item
            Me.DisplayItem = DevicePlace.DisplayPath(item, lang)
            Me.Detail = detail
            _decisions = decisions
            _decisionIndex = Math.Max(0, Array.IndexOf(decisions, fallback))
        End Sub
    End Class
End Class

' The undo list: the owner's own runs, a switch for all of FileDO's runs; Undo takes the chosen run back by number.
Public NotInheritable Class UndoListWindow

    Public Shared Sub Show(owner As CommanderWindow)
        Dim lang = owner.LanguageCode
        Dim role As Func(Of String, Brush) = AddressOf owner.Role
        Dim T = Function(k As String) CommanderText.T(k, lang)
        Dim w = MakeWindow(T("undoList.title"), role)
        w.Owner = owner
        w.FontFamily = owner.FontFamily
        w.SizeToContent = SizeToContent.Manual
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(900, SystemParameters.WorkArea.Width * 0.6)
        w.Height = Math.Min(520, SystemParameters.WorkArea.Height * 0.6)
        Dim layout As New DockPanel() With {.Margin = New Thickness(10)}
        Dim showAll As New CheckBox() With {.Content = T("undoList.all"), .Foreground = role("TextPrimary"), .Margin = New Thickness(0, 0, 0, 8)}
        showAll.IsChecked = owner.UndoListShowsAll()
        DockPanel.SetDock(showAll, Dock.Top)
        layout.Children.Add(showAll)
        Dim undo = MakeButton(T("undoList.undo"), role)
        undo.IsDefault = True
        Dim close = MakeButton(T("info.close"), role)
        close.IsCancel = True
        Dim bottom = ButtonRow(undo, close)
        bottom.Children.Insert(0, CommanderHelp.DialogHelp(w, CommanderHelpContent.UndoList, lang, role))
        DockPanel.SetDock(bottom, Dock.Bottom)
        layout.Children.Add(bottom)
        Dim box As New ListBox() With {.Background = role("SurfaceSunken"), .Foreground = role("TextPrimary"), .BorderBrush = role("Border")}
        AutomationProperties.SetName(box, w.Title)
        layout.Children.Add(box)
        w.Content = layout
        Dim rows As New List(Of UndoRow)()
        Dim finished = owner.Feed.ReadEnded()
        Dim records = owner.Runs?.All()
        Dim fill = Sub()
                       rows = ClashPlanner.UndoRows(finished, showAll.IsChecked.GetValueOrDefault(), records, lang)
                       box.Items.Clear()
                       For Each r In rows
                           Dim origin = If(String.IsNullOrEmpty(r.Origin) OrElse String.Equals(r.Origin, "owner", StringComparison.OrdinalIgnoreCase), "", "  [" & JobDetailsWindow.OriginWord(r.Origin, owner.LanguageCode) & "]")
                           box.Items.Add(r.UndoRun.ToString(CultureInfo.InvariantCulture) & "  " &
                                         If(r.Finished.HasValue, r.Finished.Value.ToString("g", CultureInfo.CurrentCulture) & "  ", "") & r.Text & origin)
                       Next
                       If box.Items.Count > 0 Then box.SelectedIndex = 0
                       undo.IsEnabled = box.Items.Count > 0
                   End Sub
        AddHandler showAll.Checked, Sub() fill()
        AddHandler showAll.Unchecked, Sub() fill()
        AddHandler undo.Click, Sub()
                                   If box.SelectedIndex < 0 OrElse box.SelectedIndex >= rows.Count Then Return
                                   Dim chosen = rows(box.SelectedIndex)
                                   owner.UndoRunNumber(chosen.UndoRun, chosen.Text)
                                   w.Close()
                               End Sub
        fill()
        AddHandler w.Loaded, Sub() box.Focus()
        w.ShowDialog()
    End Sub
End Class
