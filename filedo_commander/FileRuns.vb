Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Text.Json
Imports System.Text.Json.Nodes
Imports System.Threading
Imports Sza.AtomicFile

' File operations as FileDO runs (FILEDO-0404). Every change Commander makes to a file is one filedo.exe
' process: the steps of one F5, F6, F8 .. go to FileDO as one chain file, so a selection of any size is
' one run with one undo id and never meets the Windows command-line length. Nothing is overwritten: copy
' keeps a differing file at the destination (FileDO's default), move runs with --on-conflict keep, and
' the destination paths that were already there are listed when the run ends.

Public Enum RunKind
    Copy
    Move
    Delete      ' to the Recycle Bin
    DeleteNow   ' permanently
    NewFolder
    Rename
    CopyAs      ' one item copied in its own folder under a new name
    Attributes
    Dates
    Undo
    Command     ' a typed FileDO command or a .lst batch handed to the job host (FILEDO-0417)
    Extract     ' F5 out of an archive (FILEDO-0444)
    AddToArchive ' F5 into an open zip
    Pack        ' Alt+F5 / Alt+P: a verified zip
    PackMove    ' Alt+Shift+F5: pack, then the sources to the Recycle Bin
    Unpack      ' Alt+U and the unpack choices
    TestArchive ' Alt+Shift+F9
    Bak         ' Shift+B: a .bak copy beside each item (FILEDO-0437)
End Enum

' What one run will do: its FileDO steps and the destination paths that already exist.
Public NotInheritable Class RunPlan
    Public Property Kind As RunKind
    Public ReadOnly Property Sources As New List(Of String)()
    Public Property Destination As String
    Public ReadOnly Property Steps As New List(Of String())()
    ' Destination paths that existed before the run: FileDO leaves them as they are.
    Public ReadOnly Property Clashes As New List(Of String)()
    ' False when the clash walk stopped at its bound: more may exist than are listed.
    Public Property ClashesComplete As Boolean = True
    ' FILEDO-1986: the plan is made without looking at the destination; FindClashes fills Clashes only for
    ' those who need them, once, and counts the target folders it listed.
    Public Property ClashesSearched As Boolean
    Public Property FoldersListed As Integer
    ' FILEDO-0698: an existing destination stays; no clash rule of the user applies and nothing is asked.
    Public Property KeepExisting As Boolean
    ' FILEDO-0751: keep each item's path relative to BaseRoot under the
    ' destination instead of flattening the selection. Opt-in per run,
    ' defaulting off; an empty BaseRoot means the common parent of Sources.
    Public Property KeepTree As Boolean
    Public Property BaseRoot As String = ""
    ' The FileDO run an undo takes back.
    Public Property UndoRunId As Long
    ' Plain-language description of what the undo takes back (FILEDO-0836).
    Public Property UndoTarget As String = ""
    ' FILEDO-0419 "check first": the clashing items as settled in the clash list; Nothing = not asked.
    Public Property Settled As List(Of ClashItem)
    ' A step that fails stops the rest (an archive job whose later steps use what the first wrote).
    Public Property StopOnError As Boolean
    ' FILEDO-0701: a failed or cancelled chain rolls back what it did; needs StopOnError.
    Public Property Atomic As Boolean
    ' FILEDO-0433: a chain button's saved chain and its list file, run as they are instead of Steps.
    Public Property SavedChain As String
    Public Property ItemsFile As String
    ' FILEDO-0590 and 0597: the one "delete" or "undo" step runs elevated, on the command line, never through a chain file.
    Public Property AsAdministrator As Boolean

    ' The chain file:{"continueOnError":true,"steps":[{"args":[..]},..]} - a kept file never stops the rest.
    Public Function ChainJson() As String
        Dim list As New JsonArray()
        For Each s In Steps
            Dim args As New JsonArray()
            For Each a In s
                args.Add(JsonValue.Create(a))
            Next
            list.Add(New JsonObject() From {{"args", args}})
        Next
        Dim root As New JsonObject() From {{"continueOnError", JsonValue.Create(Not StopOnError)}, {"steps", list}}
        Return root.ToJsonString()
    End Function

    ' The arguments of the one filedo.exe process: an undo runs as itself, everything else as a chain file.
    Public Function Arguments(chainFile As String, eventsFile As String, stopFile As String) As List(Of String)
        Dim list As New List(Of String) From {"--events", eventsFile, "--stop-file", stopFile}
        If AsAdministrator Then
            list.AddRange(Steps(0))
            Return list
        End If
        If Kind = RunKind.Undo Then
            list.Add("undo")
            list.Add(UndoRunId.ToString(CultureInfo.InvariantCulture))
        ElseIf SavedChain IsNot Nothing Then
            list.AddRange({"chain", "--file", SavedChain})
            If ItemsFile IsNot Nothing Then list.AddRange({"--items-from", ItemsFile})
        Else
            list.Add("chain")
            list.Add("--file")
            list.Add(chainFile)
            If Atomic Then list.Add("--atomic")
        End If
        list.Add("--json")
        Return list
    End Function
End Class

' Builds the FileDO steps of each file action.
Public Module RunPlanner

    ' How many entries the clash walk looks at before it stops counting.
    Public Const ClashWalkBound As Integer = 20000

    Private Function NameOf_(p As String) As String
        Return Path.GetFileName(p.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar))
    End Function

    ' FILEDO-0751: the deepest folder holding every path, or "" when the paths
    ' span several roots. Comparison is case-insensitive, as the targets are
    ' Windows paths.
    Friend Function CommonRoot(paths As IEnumerable(Of String)) As String
        Dim common As String = Nothing
        For Each p In If(paths, Enumerable.Empty(Of String)())
            If String.IsNullOrEmpty(p) Then Return ""
            Dim full As String
            Try
                full = Path.GetFullPath(p.TrimEnd("\"c, "/"c))
            Catch
                Return ""
            End Try
            If common Is Nothing Then
                common = If(Directory.Exists(full), full, Path.GetDirectoryName(full))
            Else
                While common IsNot Nothing
                    Dim prefix = common.TrimEnd("\"c, "/"c) & Path.DirectorySeparatorChar
                    If String.Equals(full, common, StringComparison.OrdinalIgnoreCase) OrElse
                       full.StartsWith(prefix, StringComparison.OrdinalIgnoreCase) Then Exit While
                    common = Path.GetDirectoryName(common.TrimEnd("\"c, "/"c))
                End While
            End If
            If String.IsNullOrEmpty(common) Then Return ""
        Next
        Return If(common, "")
    End Function

    ' FILEDO-0751: the root kept paths are measured from: the plan's own base,
    ' else the common parent of its sources.
    Friend Function TreeBase(plan As RunPlan) As String
        If plan Is Nothing Then Return ""
        If Not String.IsNullOrEmpty(plan.BaseRoot) Then Return plan.BaseRoot
        Return CommonRoot(plan.Sources)
    End Function

    ' FILEDO-0751: where one source lands with keep-tree on: its path relative
    ' to the base under the destination ("" when it escapes the base - the
    ' engine refuses that item). With keep-tree off, the flat mapping.
    Friend Function CopyTarget(plan As RunPlan, src As String) As String
        If plan Is Nothing OrElse String.IsNullOrEmpty(plan.Destination) OrElse String.IsNullOrEmpty(src) Then Return ""
        If Not plan.KeepTree Then Return Path.Combine(plan.Destination, NameOf_(src))
        Dim base = TreeBase(plan)
        If String.IsNullOrEmpty(base) Then Return ""
        Dim rel As String
        Try
            rel = Path.GetRelativePath(base, src.TrimEnd("\"c, "/"c))
        Catch
            Return ""
        End Try
        If rel = "." Then Return plan.Destination
        If rel = ".." OrElse rel.StartsWith(".." & Path.DirectorySeparatorChar, StringComparison.Ordinal) Then Return ""
        Return Path.Combine(plan.Destination, rel)
    End Function

    ' F5: a folder is copied as destination\<its name>, a file into the destination folder; copy takes
    ' one source, so each item is a step of the one chain. With keep-tree on,
    ' each item lands on its tree target (missing folders made first), so the
    ' local no-host fallback keeps the structure too.
    Public Function Copy(sources As IEnumerable(Of String), destination As String,
                         Optional keepTree As Boolean = False, Optional baseRoot As String = "") As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Copy, .Destination = destination,
                                        .KeepTree = keepTree, .BaseRoot = If(baseRoot, "")}
        plan.Sources.AddRange(sources)
        If Not Directory.Exists(destination) Then plan.Steps.Add({"mkdir", destination})
        If keepTree Then
            Dim made As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            For Each s In plan.Sources
                Dim target = CopyTarget(plan, s)
                If String.IsNullOrEmpty(target) Then Continue For
                Dim dir = If(Directory.Exists(s), target,
                             If(String.Equals(target, destination, StringComparison.OrdinalIgnoreCase),
                                destination, Path.GetDirectoryName(target)))
                If String.IsNullOrEmpty(dir) Then dir = destination
                made.Add(dir)
            Next
            For Each d In made.Where(Function(dirPath) Not String.Equals(dirPath, destination, StringComparison.OrdinalIgnoreCase)).
                               OrderBy(Function(dirPath) dirPath.Length)
                plan.Steps.Add({"mkdir", d})
            Next
            For Each s In plan.Sources
                Dim target = CopyTarget(plan, s)
                If String.IsNullOrEmpty(target) Then Continue For
                If Directory.Exists(s) Then
                    plan.Steps.Add({"copy", s, target})
                Else
                    Dim parent = Path.GetDirectoryName(target)
                    plan.Steps.Add({"copy", s, If(String.IsNullOrEmpty(parent), destination, parent)})
                End If
            Next
        Else
            For Each s In plan.Sources
                If Directory.Exists(s) Then
                    plan.Steps.Add({"copy", s, Path.Combine(destination, NameOf_(s))})
                Else
                    plan.Steps.Add({"copy", s, destination})
                End If
            Next
        End If
        Return plan
    End Function

    ' F6: one move step for the whole selection; an existing destination entry is kept, never replaced.
    Public Function Move(sources As IEnumerable(Of String), destination As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Move, .Destination = destination}
        plan.Sources.AddRange(sources)
        If Not Directory.Exists(destination) Then plan.Steps.Add({"mkdir", destination})
        Dim args As New List(Of String) From {"move"}
        args.AddRange(plan.Sources)
        args.AddRange({"to", destination, "--yes", "--on-conflict", "keep"})
        plan.Steps.Add(args.ToArray())
        Return plan
    End Function

    ' F8 / Delete: to the Recycle Bin; permanently: Shift+Delete.
    Public Function Delete(sources As IEnumerable(Of String), permanently As Boolean) As RunPlan
        Dim plan As New RunPlan() With {.Kind = If(permanently, RunKind.DeleteNow, RunKind.Delete)}
        plan.Sources.AddRange(sources)
        Dim args As New List(Of String) From {"delete"}
        args.AddRange(plan.Sources)
        args.Add("--yes")
        If permanently Then args.Add("--permanent")
        plan.Steps.Add(args.ToArray())
        Return plan
    End Function

    Public Function NewFolder(folder As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.NewFolder, .Destination = folder}
        plan.Steps.Add({"mkdir", folder})
        Return plan
    End Function

    ' F2: a move inside the folder; the caller checks that the new name is free.
    Public Function Rename(source As String, newPath As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Rename, .Destination = newPath}
        plan.Sources.Add(source)
        plan.Steps.Add({"move", source, newPath, "--yes"})
        Return plan
    End Function

    ' FILEDO-0435: one FileDO chain of renames (layout or CapsLock fix), so all renamed items share one run and one undo.
    Public Function RenameBatch(pairs As IEnumerable(Of Tuple(Of String, String)), folder As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Rename, .Destination = If(folder, "")}
        If pairs Is Nothing Then Return plan
        For Each pair In pairs
            If pair Is Nothing OrElse String.IsNullOrWhiteSpace(pair.Item1) OrElse String.IsNullOrWhiteSpace(pair.Item2) Then Continue For
            If String.Equals(pair.Item1, pair.Item2, StringComparison.Ordinal) Then Continue For
            plan.Sources.Add(pair.Item1)
            plan.Steps.Add({"move", pair.Item1, pair.Item2, "--yes"})
        Next
        If plan.Sources.Count = 1 Then plan.Destination = pairs.First().Item2
        Return plan
    End Function

    ' Shift+F5: a copy beside the original under a new name.
    Public Function CopyAs(source As String, newPath As String) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.CopyAs, .Destination = newPath}
        plan.Sources.Add(source)
        plan.Steps.Add({"copy", source, newPath})
        Return plan
    End Function

    ' Shift+B: "<name>.bak" beside each item; a taken name gets a number, nothing is replaced. One chain,
    ' so one run and one undo.
    Public Function Bak(sources As IEnumerable(Of String)) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Bak}
        plan.Sources.AddRange(sources)
        For Each s In plan.Sources
            Dim stem = s.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)
            Dim target = stem & ".bak"
            Dim n = 2
            While File.Exists(target) OrElse Directory.Exists(target)
                target = stem & " (" & n.ToString(CultureInfo.InvariantCulture) & ").bak"
                n += 1
            End While
            plan.Steps.Add({"copy", s, target})
        Next
        Return plan
    End Function

    ' Alt+A: changes are "+r", "-h" ..; the verb is FileDO's attrib (FILEDO-0398).
    Public Function Attributes(sources As IEnumerable(Of String), changes As IEnumerable(Of String), recurse As Boolean) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Attributes}
        plan.Sources.AddRange(sources)
        Dim args As New List(Of String) From {"attrib"}
        args.AddRange(plan.Sources)
        args.AddRange(changes)
        If recurse Then args.Add("--recurse")
        plan.Steps.Add(args.ToArray())
        Return plan
    End Function

    ' Change dates: FileDO's touch (FILEDO-0398) with the chosen date and the stamps to set.
    Public Function Dates(sources As IEnumerable(Of String), stamp As DateTime, modified As Boolean, created As Boolean,
                          accessed As Boolean, recurse As Boolean) As RunPlan
        Dim plan As New RunPlan() With {.Kind = RunKind.Dates}
        plan.Sources.AddRange(sources)
        Dim args As New List(Of String) From {"touch"}
        args.AddRange(plan.Sources)
        args.AddRange({"--date", stamp.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture)})
        If modified Then args.Add("--modified")
        If created Then args.Add("--created")
        If accessed Then args.Add("--accessed")
        If recurse Then args.Add("--recurse")
        plan.Steps.Add(args.ToArray())
        Return plan
    End Function

    Public Function Undo(fileDoRun As Long, Optional targetDescription As String = "") As RunPlan
        Return New RunPlan() With {.Kind = RunKind.Undo, .UndoRunId = fileDoRun, .UndoTarget = If(targetDescription, "")}
    End Function

    ' The destination paths that already exist: a file or folder of the same name, and inside a folder
    ' that is merged, each file that is there already. The walk skips reparse points and stops at its bound.
    ' With keep-tree on, targets are the tree targets (CopyTarget); an item
    ' the engine would refuse has no target and is skipped here.
    ' FILEDO-1986: each target folder is listed once and names are matched in memory, never one probe per file.
    Friend Sub FindClashes(plan As RunPlan)
        If plan.ClashesSearched Then Return
        plan.ClashesSearched = True
        If String.IsNullOrEmpty(plan.Destination) OrElse Not Directory.Exists(plan.Destination) Then Return
        Dim listed As New Dictionary(Of String, TargetFolder)(StringComparer.OrdinalIgnoreCase)
        Dim budget = ClashWalkBound
        For Each s In plan.Sources
            Dim target = CopyTarget(plan, s)
            If String.IsNullOrEmpty(target) Then Continue For
            If Directory.Exists(s) Then
                Dim there = EntryAt(plan, listed, target)
                If there = TargetEntry.File Then
                    plan.Clashes.Add(target)
                ElseIf there = TargetEntry.Folder Then
                    Dim options As New EnumerationOptions() With {.RecurseSubdirectories = True, .IgnoreInaccessible = True,
                                                                  .AttributesToSkip = FileAttributes.ReparsePoint}
                    Try
                        For Each f In Directory.EnumerateFiles(s, "*", options)
                            budget -= 1
                            If budget < 0 Then
                                plan.ClashesComplete = False
                                Return
                            End If
                            Dim t = Path.Combine(target, Path.GetRelativePath(s, f))
                            If EntryAt(plan, listed, t) = TargetEntry.File Then plan.Clashes.Add(t)
                        Next
                    Catch
                        plan.ClashesComplete = False
                    End Try
                End If
            ElseIf EntryAt(plan, listed, target) <> TargetEntry.None Then
                plan.Clashes.Add(target)
            End If
            budget -= 1
            If budget < 0 Then
                plan.ClashesComplete = False
                Return
            End If
        Next
    End Sub

    Private Enum TargetEntry
        None
        File
        Folder
    End Enum

    Private NotInheritable Class TargetFolder
        Public ReadOnly Files As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Public ReadOnly Folders As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    End Class

    ' What the destination holds at this path, from the one listing of its folder.
    Private Function EntryAt(plan As RunPlan, listed As Dictionary(Of String, TargetFolder), full As String) As TargetEntry
        Dim trimmed = full.TrimEnd("\"c)
        If String.Equals(trimmed, plan.Destination.TrimEnd("\"c), StringComparison.OrdinalIgnoreCase) Then Return TargetEntry.Folder
        Dim parent = Path.GetDirectoryName(trimmed)
        If String.IsNullOrEmpty(parent) Then Return If(Directory.Exists(full), TargetEntry.Folder, TargetEntry.None)
        Dim folder As TargetFolder = Nothing
        If Not listed.TryGetValue(parent, folder) Then
            folder = ListTarget(plan, parent)
            listed(parent) = folder
        End If
        Dim name = Path.GetFileName(trimmed)
        If folder.Files.Contains(name) Then Return TargetEntry.File
        Return If(folder.Folders.Contains(name), TargetEntry.Folder, TargetEntry.None)
    End Function

    ' A missing folder holds nothing; one that cannot be read leaves the answer incomplete.
    Private Function ListTarget(plan As RunPlan, parent As String) As TargetFolder
        Dim folder As New TargetFolder()
        plan.FoldersListed += 1
        Try
            Dim options As New EnumerationOptions() With {.AttributesToSkip = CType(0, FileAttributes), .IgnoreInaccessible = False}
            For Each entry In New DirectoryInfo(parent).EnumerateFileSystemInfos("*", options)
                If (entry.Attributes And FileAttributes.Directory) <> 0 Then folder.Folders.Add(entry.Name) Else folder.Files.Add(entry.Name)
            Next
        Catch ex As DirectoryNotFoundException
        Catch ex As IOException When File.Exists(parent)
        Catch
            plan.ClashesComplete = False
        End Try
        Return folder
    End Function
End Module

' One run as Commander keeps it on disk: what ran, its process, its end and its FileDO run id.
Public NotInheritable Class RunRecord
    Public Property Id As String
    Public Property Kind As RunKind
    Public Property Started As DateTime
    Public Property Finished As DateTime?
    ' running | done | stopped | failed | cut-off | undone
    Public Property State As String = "running"
    Public Property Pid As Integer
    Public Property ExitCode As Integer?
    Public Property Verdict As String
    Public Property Message As String
    ' FileDO's run id: "filedo undo <FileDoRun>" takes the run back; 0 = nothing to undo.
    Public Property FileDoRun As Long
    ' For an undo: the FileDO run it took back and its plain-language description.
    Public Property UndoOf As Long
    Public Property UndoTarget As String = ""
    ' FILEDO-0597: what an elevated undo reports as restored.
    Public Property Restored As Long?
    Public Property Items As Integer
    Public Property FirstItem As String
    Public Property Destination As String
    ' FILEDO-0751: the tree mode of the run, so a redo repeats it. False/empty
    ' is the flat copy every older record holds.
    Public Property KeepTree As Boolean
    Public Property BaseRoot As String = ""
    Public Property Clashes As List(Of String) = New List(Of String)()
    Public Property ClashCount As Integer
    Public Property ClashesComplete As Boolean = True
    ' FILEDO-0419: the clash and failed-item list files of a finished job (empty when none).
    Public Property ClashList As String = ""
    Public Property FailedList As String = ""
    ' A job of FileDO's tray host (FILEDO-0417): its run id there, the events file it named, where it went
    ' (now, line or queue), the queue and whether it runs at low priority. Empty for a run of Commander's own.
    Public Property HostRunId As String = ""
    Public Property EventsPath As String = ""
    Public Property Place As String = ""
    Public Property QueueName As String = ""
    Public Property LowPriority As Boolean

    ' Ctrl+Z may take it back: it changed something FileDO can undo and was not undone yet.
    Public ReadOnly Property Undoable As Boolean
        Get
            Return FileDoRun > 0 AndAlso Kind <> RunKind.Undo AndAlso
                   (State = "done" OrElse State = "stopped" OrElse State = "failed")
        End Get
    End Property
End Class

' Commander's own list of runs: %LOCALAPPDATA%\FileDO\Commander\runs\<id>.json beside the run's chain,
' events and stop files. Only Commander writes here, so Ctrl+Z never meets another program's run.
Public NotInheritable Class RunStore
    Public Const FolderVariable As String = "FILEDO_COMMANDER_RUNS"
    Public Const Kept As Integer = 200
    Public Shared ReadOnly StaleHostedAge As TimeSpan = TimeSpan.FromDays(1)

    Private Shared ReadOnly Options As New JsonSerializerOptions() With {.WriteIndented = True}
    Private Shared ReadOnly Gate As New Object()
    Private Shared ReadOnly RecordSuffixes As String() = {
        ".json", ".chain.json", ".items.chain.json", ".settled.chain.json", ".redo.chain.json",
        ".events.jsonl", ".stop", ".items.txt", ".settled", ".tool.txt", ".redo"
    }
    Private Shared _counter As Integer

    Public ReadOnly Property Folder As String
    ' Resolved dynamically via JobFeed.DefaultCardsDir() when unset so FILEDO_STATE_DIR changes apply.
    Public Property CardsDir As String = Nothing
    Public Property IsProcessAlive As Func(Of Integer, Long, Boolean) = AddressOf JobFeed.ProcessAlive
    Public Property IsHostAlive As Func(Of Boolean) = Function() PipeJobSink.PipeListens(PipeJobSink.PipeName())
    Public Property Clock As Func(Of DateTime) = Function() DateTime.UtcNow
    Friend Property LastFilesRead As Integer

    Private Structure RecordFileKey
        Public Path As String
        Public Id As String
        Public Bucket As Integer
        Public Head As String
        Public Seq As Long
    End Structure

    Private NotInheritable Class CardSnapshot
        Public State As String = ""
        Public Pid As Integer
        Public PidStart As Long
        Public Verdict As String = ""
        Public ExitCode As Integer?
    End Class

    Public Sub New(folder As String)
        Me.Folder = folder
    End Sub

    Public Shared Function OpenDefault() As RunStore
        Dim chosen = Environment.GetEnvironmentVariable(FolderVariable)
        If String.IsNullOrWhiteSpace(chosen) Then
            chosen = Path.Combine(CommanderAppData.CommanderRoot(), "runs")
        End If
        Return New RunStore(chosen)
    End Function

    Public Function NewId() As String
        Dim n = Interlocked.Increment(_counter)
        Return DateTime.Now.ToString("yyyyMMdd-HHmmss-fff", CultureInfo.InvariantCulture) & "-" &
               Environment.ProcessId.ToString(CultureInfo.InvariantCulture) & "-" & n.ToString(CultureInfo.InvariantCulture)
    End Function

    Public Function PathOf(id As String, suffix As String) As String
        Return Path.Combine(Folder, id & suffix)
    End Function

    ' Atomic: a temporary file renamed over the record.
    Public Sub Save(record As RunRecord)
        SyncLock Gate
            Directory.CreateDirectory(Folder)
            Dim target = PathOf(record.Id, ".json")
            Try
                AtomicFile.WriteAllBytes(target, New UTF8Encoding(False).GetBytes(JsonSerializer.Serialize(record, Options)))
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                CommanderAppData.LogSaveFailure("RunStore", target, ex)
                Throw
            End Try
        End SyncLock
    End Sub

    Public Function Load(id As String) As RunRecord
        Try
            Return JsonSerializer.Deserialize(Of RunRecord)(File.ReadAllText(PathOf(id, ".json")))
        Catch
            Return Nothing
        End Try
    End Function

    Private Shared Function MakeFileKey(fullPath As String) As RecordFileKey
        Dim id = Path.GetFileNameWithoutExtension(fullPath)
        If id.Length >= 23 AndAlso id(8) = "-"c AndAlso id(15) = "-"c AndAlso id(19) = "-"c AndAlso Char.IsDigit(id(0)) Then
            Dim lastDash = id.LastIndexOf("-"c)
            If lastDash > 19 AndAlso lastDash < id.Length - 1 Then
                Dim seq As Long
                If Long.TryParse(id.Substring(lastDash + 1), NumberStyles.None, CultureInfo.InvariantCulture, seq) Then
                    Return New RecordFileKey() With {.Path = fullPath, .Id = id, .Bucket = 1, .Head = id.Substring(0, 19), .Seq = seq}
                End If
            End If
        End If
        Dim i = id.Length
        While i > 0 AndAlso id(i - 1) >= "0"c AndAlso id(i - 1) <= "9"c
            i -= 1
        End While
        If i < id.Length Then
            Dim num As Long
            If Long.TryParse(id.Substring(i), NumberStyles.None, CultureInfo.InvariantCulture, num) Then
                Return New RecordFileKey() With {.Path = fullPath, .Id = id, .Bucket = 0, .Head = id.Substring(0, i), .Seq = num}
            End If
        End If
        Return New RecordFileKey() With {.Path = fullPath, .Id = id, .Bucket = 0, .Head = id, .Seq = -1L}
    End Function

    Private Function RecordFilesNewestFirst() As List(Of String)
        Dim result As New List(Of String)()
        If Not Directory.Exists(Folder) Then Return result
        Dim keys As New List(Of RecordFileKey)()
        For Each f In Directory.EnumerateFiles(Folder, "*.json")
            If f.EndsWith(".chain.json", StringComparison.OrdinalIgnoreCase) Then Continue For
            keys.Add(MakeFileKey(f))
        Next
        keys.Sort(Function(a, b)
                      Dim c = b.Bucket.CompareTo(a.Bucket)
                      If c <> 0 Then Return c
                      c = String.CompareOrdinal(b.Head, a.Head)
                      If c <> 0 Then Return c
                      c = b.Seq.CompareTo(a.Seq)
                      If c <> 0 Then Return c
                      Return String.CompareOrdinal(b.Id, a.Id)
                  End Function)
        For Each k In keys
            result.Add(k.Path)
        Next
        Return result
    End Function

    ' Every record, oldest first.
    Public Function All() As List(Of RunRecord)
        LastFilesRead = 0
        Dim result As New List(Of RunRecord)()
        If Not Directory.Exists(Folder) Then Return result
        For Each f In Directory.EnumerateFiles(Folder, "*.json")
            If f.EndsWith(".chain.json", StringComparison.OrdinalIgnoreCase) Then Continue For
            Try
                LastFilesRead += 1
                Dim r = JsonSerializer.Deserialize(Of RunRecord)(File.ReadAllText(f))
                If r IsNot Nothing AndAlso Not String.IsNullOrEmpty(r.Id) Then result.Add(r)
            Catch
                ' A record that cannot be read is left out, never shown half.
            End Try
        Next
        Return result.OrderBy(Function(r) r.Started).ThenBy(Function(r) r.Id, StringComparer.Ordinal).ToList()
    End Function

    ' Reads records newest first and stops at the first hit; requiredText skips JSON parsing on misses.
    Public Function FindLast(predicate As Func(Of RunRecord, Boolean), Optional requiredText As String = Nothing,
                             Optional textComparison As StringComparison = StringComparison.Ordinal) As RunRecord
        LastFilesRead = 0
        If predicate Is Nothing Then Return Nothing
        For Each f In RecordFilesNewestFirst()
            Dim text As String
            Try
                LastFilesRead += 1
                text = File.ReadAllText(f)
            Catch
                Continue For
            End Try
            If Not String.IsNullOrEmpty(requiredText) AndAlso Not text.Contains(requiredText, textComparison) Then Continue For
            Try
                Dim r = JsonSerializer.Deserialize(Of RunRecord)(text)
                If r IsNot Nothing AndAlso Not String.IsNullOrEmpty(r.Id) AndAlso predicate(r) Then Return r
            Catch
                ' A record that cannot be read is skipped, never shown half.
            End Try
        Next
        Return Nothing
    End Function

    ' The run Ctrl+Z takes back: the newest one of Commander's own that can still be undone.
    Public Function LastUndoable() As RunRecord
        Return FindLast(Function(r) r.Undoable)
    End Function

    Public Function FindLastByFileDoRun(fileDoRun As Long) As RunRecord
        If fileDoRun <= 0 Then Return Nothing
        Return FindLast(Function(r) r.FileDoRun = fileDoRun AndAlso r.Kind <> RunKind.Undo,
                        fileDoRun.ToString(CultureInfo.InvariantCulture))
    End Function

    Public Function FindLastByHostRunId(hostRunId As String) As RunRecord
        If String.IsNullOrEmpty(hostRunId) Then Return Nothing
        Return FindLast(Function(r) String.Equals(r.HostRunId, hostRunId, StringComparison.OrdinalIgnoreCase) AndAlso r.Kind <> RunKind.Undo,
                        hostRunId, StringComparison.OrdinalIgnoreCase)
    End Function

    Public Function FindUndoableByFileDoRun(fileDoRun As Long) As List(Of RunRecord)
        LastFilesRead = 0
        Dim result As New List(Of RunRecord)()
        If fileDoRun <= 0 Then Return result
        Dim needle = fileDoRun.ToString(CultureInfo.InvariantCulture)
        For Each f In RecordFilesNewestFirst()
            Dim text As String
            Try
                LastFilesRead += 1
                text = File.ReadAllText(f)
            Catch
                Continue For
            End Try
            If Not text.Contains(needle, StringComparison.Ordinal) Then Continue For
            Try
                Dim r = JsonSerializer.Deserialize(Of RunRecord)(text)
                If r IsNot Nothing AndAlso Not String.IsNullOrEmpty(r.Id) AndAlso r.FileDoRun = fileDoRun AndAlso r.Undoable Then
                    result.Add(r)
                End If
            Catch
            End Try
        Next
        Return result
    End Function

    Private Shared Function StateFromVerdict(verdict As String, Optional exitCode As Integer? = Nothing) As String
        If String.Equals(verdict, "Stopped", StringComparison.OrdinalIgnoreCase) Then Return "stopped"
        If String.Equals(verdict, "Failed", StringComparison.OrdinalIgnoreCase) Then Return "failed"
        If String.Equals(verdict, "Passed", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(verdict, "Done", StringComparison.OrdinalIgnoreCase) Then Return "done"
        If exitCode.HasValue AndAlso exitCode.Value <> 0 Then Return "failed"
        Return "done"
    End Function

    Private Shared Function ReadCardInfo(cardPath As String) As CardSnapshot
        Try
            If Not File.Exists(cardPath) Then Return Nothing
            Dim node As JsonNode
            Using stream As New FileStream(cardPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                Using reader As New StreamReader(stream, Encoding.UTF8)
                    node = JsonNode.Parse(reader.ReadToEnd())
                End Using
            End Using
            If node Is Nothing Then Return Nothing
            Dim snap As New CardSnapshot() With {
                .State = If(CStr(node("state")), ""),
                .Verdict = If(CStr(node("verdict")), ""),
                .Pid = CInt(NumberIn(node, "pid")),
                .PidStart = NumberIn(node, "pidStart")
            }
            Dim codeNode = TryCast(node("exitCode"), JsonValue)
            Dim code As Integer
            If codeNode IsNot Nothing AndAlso codeNode.TryGetValue(Of Integer)(code) Then snap.ExitCode = code
            Return snap
        Catch
            Return Nothing
        End Try
    End Function

    Private Sub SaveSettled(r As RunRecord, now As DateTime)
        r.Finished = If(r.Finished, now)
        Try
            Save(r)
        Catch
        End Try
    End Sub

    ' Records left "running" by a Commander that closed: a run that ended meanwhile is settled from its
    ' events file or run card; one whose process and host are gone with no result is marked cut-off.
    Public Function Settle() As List(Of RunRecord)
        Dim cut As New List(Of RunRecord)()
        Dim now = Clock.Invoke()
        Dim cards = If(String.IsNullOrEmpty(CardsDir), JobFeed.DefaultCardsDir(), CardsDir)
        Dim hostAliveChecked = False
        Dim hostAlive = False
        For Each r In All().Where(Function(x) x.State = "running")
            If r.Pid > 0 AndAlso ProcessAlive(r.Pid) Then Continue For
            Dim hosted = Not String.IsNullOrEmpty(r.HostRunId)
            Dim eventsFile = If(hosted, r.EventsPath, PathOf(r.Id, ".events.jsonl"))
            Dim result = ReadResult(eventsFile)
            If result IsNot Nothing Then
                r.Verdict = result.Item1
                r.FileDoRun = result.Item2
                r.State = StateFromVerdict(result.Item1)
                SaveSettled(r, now)
                Continue For
            End If
            If Not hosted Then
                r.State = "cut-off"
                cut.Add(r)
                SaveSettled(r, now)
                Continue For
            End If
            Dim cardPath = If(Not String.IsNullOrEmpty(cards) AndAlso
                              r.HostRunId.IndexOfAny({Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar}) < 0,
                              Path.Combine(cards, r.HostRunId & ".json"), "")
            Dim card = If(cardPath <> "", ReadCardInfo(cardPath), Nothing)
            If card IsNot Nothing Then
                If card.State <> "running" AndAlso card.State <> "queued" Then
                    result = ReadResult(eventsFile)
                    If result IsNot Nothing Then
                        r.Verdict = result.Item1
                        r.FileDoRun = result.Item2
                        r.State = StateFromVerdict(result.Item1)
                    Else
                        r.Verdict = card.Verdict
                        r.ExitCode = card.ExitCode
                        r.State = StateFromVerdict(card.Verdict, card.ExitCode)
                    End If
                    SaveSettled(r, now)
                    Continue For
                ElseIf card.Pid > 0 Then
                    If IsProcessAlive.Invoke(card.Pid, card.PidStart) Then Continue For
                    result = ReadResult(eventsFile)
                    If result IsNot Nothing Then
                        r.Verdict = result.Item1
                        r.FileDoRun = result.Item2
                        r.State = StateFromVerdict(result.Item1)
                        SaveSettled(r, now)
                        Continue For
                    End If
                    card = ReadCardInfo(cardPath)
                    If card IsNot Nothing AndAlso card.State <> "running" AndAlso card.State <> "queued" Then
                        r.Verdict = card.Verdict
                        r.ExitCode = card.ExitCode
                        r.State = StateFromVerdict(card.Verdict, card.ExitCode)
                        SaveSettled(r, now)
                        Continue For
                    End If
                    r.State = "cut-off"
                    cut.Add(r)
                    SaveSettled(r, now)
                    Continue For
                End If
            End If
            ' No run card, or a card without a process id: settle only after a day when no host listens.
            If (now - r.Started) <= StaleHostedAge Then Continue For
            If Not hostAliveChecked Then
                hostAlive = IsHostAlive.Invoke()
                hostAliveChecked = True
            End If
            If hostAlive Then Continue For
            r.State = "cut-off"
            cut.Add(r)
            SaveSettled(r, now)
        Next
        Return cut
    End Function

    Private Sub DeleteRecordFiles(id As String)
        For Each suffix In RecordSuffixes
            Try
                File.Delete(PathOf(id, suffix))
            Catch
            End Try
        Next
    End Sub

    ' Drops stale cut-off records first (so they never evict real completed runs), then keeps the newest records.
    Public Sub Prune(Optional keep As Integer = Kept)
        Dim records = All()
        Dim now = Clock.Invoke()
        Dim remaining As New List(Of RunRecord)()
        For Each r In records
            If r.State = "cut-off" AndAlso (now - r.Started) > StaleHostedAge Then
                DeleteRecordFiles(r.Id)
            Else
                remaining.Add(r)
            End If
        Next
        For Each r In remaining.Take(Math.Max(0, remaining.Count - keep))
            If r.State = "running" Then Continue For
            DeleteRecordFiles(r.Id)
        Next
    End Sub

    Friend Shared Function ProcessAlive(pid As Integer) As Boolean
        If pid <= 0 Then Return False
        Try
            Using p = Process.GetProcessById(pid)
                Return Not p.HasExited AndAlso p.ProcessName.StartsWith("filedo", StringComparison.OrdinalIgnoreCase)
            End Using
        Catch
            Return False
        End Try
    End Function

    ' The verdict and FileDO run id of the last "result" event, or Nothing.
    Friend Shared Function ReadResult(eventsFile As String) As Tuple(Of String, Long)
        Dim offset As Long = 0
        Return ReadResult(eventsFile, offset)
    End Function

    ' Incremental read from a tracked byte offset so polling does not re-parse the whole log every tick.
    ' kept: the files the run left alone because they were there already (FILEDO-1986). A line still being
    ' written is read again next time.
    Friend Shared Function ReadResult(eventsFile As String, ByRef offset As Long, Optional ByRef kept As Long = 0) As Tuple(Of String, Long)
        Try
            If Not File.Exists(eventsFile) Then Return Nothing
            Dim found As Tuple(Of String, Long) = Nothing
            Using stream As New FileStream(eventsFile, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
                If offset < 0 OrElse offset > stream.Length Then offset = 0
                If offset = stream.Length Then Return Nothing
                stream.Seek(offset, SeekOrigin.Begin)
                Dim read As New MemoryStream()
                stream.CopyTo(read)
                Dim bytes = read.ToArray()
                For Each line In Encoding.UTF8.GetString(bytes).Split(ChrW(10))
                    If line.Trim().Length = 0 Then Continue For
                    Try
                        Dim node = JsonNode.Parse(line.TrimStart(ChrW(&HFEFF)))
                        If String.Equals(CStr(node?("kind")), "result", StringComparison.Ordinal) Then
                            Dim data = node("data")
                            found = Tuple.Create(If(CStr(data?("verdict")), ""), RunIdIn(data?("numbers")))
                            kept = NumberIn(data?("numbers"), "keptFiles") + NumberIn(data?("numbers"), "alreadyThereFiles")
                        End If
                    Catch
                    End Try
                Next
                offset += Array.LastIndexOf(bytes, CByte(10)) + 1
            End Using
            Return found
        Catch
            Return Nothing
        End Try
    End Function

    Friend Shared Function RunIdIn(node As JsonNode) As Long
        Return NumberIn(node, "runId")
    End Function

    Private Shared Function NumberIn(node As JsonNode, name As String) As Long
        Try
            Dim v = node?(name)
            If v Is Nothing Then Return 0
            Return v.GetValue(Of Long)()
        Catch
            Return 0
        End Try
    End Function
End Class

' One filedo.exe process for one plan: started hidden with its events and stop files, its --json
' answer read when it ends, its record kept up to date in the store.
Public NotInheritable Class RunProcess
    Public ReadOnly Property Plan As RunPlan
    Public ReadOnly Property Record As RunRecord
    Public ReadOnly Property Store As RunStore
    Public ReadOnly Property CommandLine As String

    Private ReadOnly _process As Process
    Private ReadOnly _output As Task(Of String)

    Private Sub New(plan As RunPlan, record As RunRecord, store As RunStore, process As Process, output As Task(Of String), line As String)
        Me.Plan = plan
        Me.Record = record
        Me.Store = store
        _process = process
        _output = output
        CommandLine = line
    End Sub

    ' Starts the run; Nothing when filedo.exe cannot be started (the record says why).
    Public Shared Function Start(plan As RunPlan, store As RunStore, exe As String) As RunProcess
        Dim record As New RunRecord() With {
            .Id = store.NewId(), .Kind = plan.Kind, .Started = DateTime.UtcNow, .Items = plan.Sources.Count,
            .FirstItem = plan.Sources.FirstOrDefault(), .Destination = plan.Destination, .UndoOf = plan.UndoRunId,
            .UndoTarget = plan.UndoTarget,
            .KeepTree = plan.KeepTree, .BaseRoot = plan.BaseRoot,
            .ClashCount = plan.Clashes.Count, .ClashesComplete = plan.ClashesComplete,
            .Clashes = plan.Clashes.Take(200).ToList()
        }
        Directory.CreateDirectory(store.Folder)
        Dim chainFile = store.PathOf(record.Id, ".chain.json")
        Dim stopFile = store.PathOf(record.Id, ".stop")
        If plan.Kind <> RunKind.Undo AndAlso plan.SavedChain Is Nothing AndAlso Not plan.AsAdministrator Then
            File.WriteAllText(chainFile, plan.ChainJson(), New UTF8Encoding(False))
        End If
        Dim arguments = plan.Arguments(chainFile, store.PathOf(record.Id, ".events.jsonl"), stopFile)
        Dim line = ArgQuoting.JoinArgs(arguments)
        Dim info As ProcessStartInfo
        If plan.AsAdministrator Then
            ' Windows gives an elevated run no environment of ours, so its owner mark is an argument.
            info = AdminDelete.StartInfo(exe, {"--origin", "owner"}.Concat(arguments))
        Else
            info = New ProcessStartInfo(exe) With {
                .UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardOutput = True, .RedirectStandardError = True,
                .RedirectStandardInput = True, .StandardOutputEncoding = Encoding.UTF8, .StandardErrorEncoding = Encoding.UTF8,
                .WorkingDirectory = Path.GetDirectoryName(exe)
            }
            Places.MarkOwner(info)
            For Each a In arguments
                info.ArgumentList.Add(a)
            Next
        End If
        Dim p As Process
        Try
            p = Process.Start(info)
        Catch ex As Exception
            record.State = "failed"
            record.Message = ex.Message
            record.Finished = DateTime.UtcNow
            store.Save(record)
            Return Nothing
        End Try
        record.Pid = p.Id
        store.Save(record)
        ' An elevated run has no redirected streams: its answer is the events file.
        If plan.AsAdministrator Then Return New RunProcess(plan, record, store, p, Task.FromResult(""), line)
        ' FileDO never waits for an answer: its input is closed, so every prompt takes the safe branch.
        Try
            p.StandardInput.Close()
        Catch
        End Try
        Dim errors = p.StandardError.ReadToEndAsync()
        Return New RunProcess(plan, record, store, p, p.StandardOutput.ReadToEndAsync(), line)
    End Function

    Public ReadOnly Property HasEnded As Boolean
        Get
            Return _process.HasExited
        End Get
    End Property

    ' Stop: FileDO's stop file; the run ends cleanly at its next check (within a quarter second).
    Public Sub [Stop]()
        Try
            File.WriteAllText(Store.PathOf(Record.Id, ".stop"), "stop")
        Catch
        End Try
    End Sub

    ' Waits for the end and settles the record from FileDO's answer.
    Public Async Function WaitAsync() As Task(Of RunRecord)
        ' An elevated process gives no more than its handle, so it is waited for on a pool thread.
        If Plan.AsAdministrator Then
            Await Task.Run(Sub() _process.WaitForExit()).ConfigureAwait(False)
        Else
            Await _process.WaitForExitAsync().ConfigureAwait(False)
        End If
        Dim text = Await _output.ConfigureAwait(False)
        Settle(_process.ExitCode, text)
        _process.Dispose()
        Try
            File.Delete(Store.PathOf(Record.Id, ".stop"))
        Catch
        End Try
        Store.Save(Record)
        Return Record
    End Function

    ' exit 0 done, 2 done with kept or skipped items, 16 stopped, anything else failed.
    Private Sub Settle(exitCode As Integer, text As String)
        Record.ExitCode = exitCode
        Record.Finished = DateTime.UtcNow
        Dim answer = ParseAnswer(text)
        If answer IsNot Nothing Then
            Record.Verdict = CStr(answer("verdict"))
            Record.Message = CStr(answer("message"))
            Dim id = RunStore.RunIdIn(answer("undo"))
            If id = 0 AndAlso Record.Kind <> RunKind.Undo Then id = RunStore.RunIdIn(answer("numbers"))
            If Record.Kind <> RunKind.Undo Then Record.FileDoRun = id
        Else
            Dim result = RunStore.ReadResult(Store.PathOf(Record.Id, ".events.jsonl"))
            If result IsNot Nothing Then
                Record.Verdict = result.Item1
                If Record.Kind <> RunKind.Undo Then Record.FileDoRun = result.Item2
            End If
        End If
        If Plan.AsAdministrator AndAlso Record.Kind = RunKind.Undo Then
            Record.Restored = AdminDelete.Restored(Store.PathOf(Record.Id, ".events.jsonl"))
        End If
        Select Case exitCode
            Case 0
                Record.State = "done"
            Case 2
                ' A delete run by itself (elevated) kept nothing on purpose: 2 is a failure there.
                Record.State = If(Plan.AsAdministrator, "failed", "done")
            Case 16
                Record.State = "stopped"
            Case Else
                Record.State = "failed"
        End Select
        If Plan.AsAdministrator AndAlso Record.State = "failed" AndAlso String.IsNullOrEmpty(Record.Message) Then
            Dim said As New StripJob() With {.EventsPath = Store.PathOf(Record.Id, ".events.jsonl")}
            JobFeed.ReadEvents(said)
            If said.Problems.Count > 0 Then Record.Message = said.Problems(said.Problems.Count - 1)
        End If
    End Sub

    ' FileDO's --json answer: the last line that is a JSON object.
    Friend Shared Function ParseAnswer(text As String) As JsonNode
        If String.IsNullOrWhiteSpace(text) Then Return Nothing
        For Each line In text.Split({ControlChars.Lf}, StringSplitOptions.RemoveEmptyEntries).Reverse()
            Dim t = line.Trim()
            If t.StartsWith("{", StringComparison.Ordinal) Then
                Try
                    Return JsonNode.Parse(t)
                Catch
                End Try
            End If
        Next
        Return Nothing
    End Function
End Class
