Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Threading
Imports System.Threading.Tasks

' 7-Zip's work from the panels (FILEDO-0445): copy out, add, pack, unpack and test. Each is a job of
' Commander's own on the jobs strip, shown with the time since its start and stopped from its line.
' 7-Zip only writes into new places - a new archive, a new folder or a staging folder; moving what it
' extracted over to the destination, and sending packed sources to the Recycle Bin, are FileDO jobs, so
' every change to the owner's files is still FileDO's.
Partial Public NotInheritable Class CommanderWindow

    ' The self-test runs 7-Zip's work in place instead of off the window's thread.
    Friend Property SevenZipInline As Boolean

    Private NotInheritable Class SevenZipOutcome
        Public Problem As String
        Public Note As String
        Public Stopped As Boolean
        ' The FileDO job that finishes the work.
        Public Follow As RunPlan
        ' What shows the answer, on the window's thread.
        Public Done As Action
    End Class

    ' The running jobs that end with the window; a pack is left to finish its archive.
    Private ReadOnly _sevenZipEnding As New List(Of Tuple(Of CancellationTokenSource, Task))()

    ' The kinds and the chosen copy from the settings; 7-Zip is then looked for off the window's thread.
    Private Sub AttachSevenZip()
        ApplyArchiveKinds()
        Dim chosen As String = Nothing
        If ProgramFinder.ReadPinned(_store.PcPart).TryGetValue(SevenZip.PinKey, chosen) Then SevenZip.Pinned = chosen
        Task.Run(Function() SevenZip.Found).ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() RefreshArchiveKinds()))
        AddHandler Closed, Sub()
                               SevenZip.StopCopies()
                               For Each running In _sevenZipEnding
                                   running.Item1.Cancel()
                               Next
                               ' 7-Zip is stopped before the program ends.
                               Task.WaitAll(_sevenZipEnding.Select(Function(r) r.Item2).ToArray(), 3000)
                           End Sub
    End Sub

    Friend Sub RefreshArchiveKinds()
        For Each id In {"arc.unpackHere", "arc.unpack", "arc.test"}
            Actions.Find(id).FileKinds = Places.ArchiveKinds
        Next
    End Sub

    Private Sub StartSevenZipJob(what As String, path As String, endsWithWindow As Boolean,
                                 work As Func(Of CancellationToken, SevenZipOutcome), Optional verb As String = "7z")
        Dim job As New StripJob() With {.RunId = "7z-" & Guid.NewGuid().ToString("N").Substring(0, 8), .Verb = verb,
                                        .CardState = "running", .StartedAt = Feed.Clock.Invoke(), .Describe = what,
                                        .Cancel = New CancellationTokenSource()}
        job.Args.Add(path)
        Feed.AddLocal(job)
        RefreshStrip()
        Dim token = job.Cancel.Token
        Dim guarded = Function() As SevenZipOutcome
                          Try
                              Return work(token)
                          Catch ex As Exception
                              Return New SevenZipOutcome() With {.Problem = TF("arc.7z.failed", ex.Message)}
                          End Try
                      End Function
        Dim finish = Sub(outcome As SevenZipOutcome)
                         job.CardState = "done"
                         job.FinishedAt = Feed.Clock.Invoke()
                         job.ExitCode = If(outcome.Problem Is Nothing AndAlso Not outcome.Stopped, 0, 1)
                         job.Verdict = If(outcome.Stopped, "Stopped", If(outcome.Problem Is Nothing, "Done", "Failed"))
                         If outcome.Problem IsNot Nothing Then job.Problems.Add(outcome.Problem)
                         Dim said = If(outcome.Problem, outcome.Note)
                         If said IsNot Nothing Then ShowNote(ActiveHost, said)
                         Dim follow = outcome.Follow
                         If follow IsNot Nothing Then
                             Dim choice As New JobChoice() With {.Place = JobPlace.Background}
                             Dim answer As JobAnswer = Nothing
                             If SevenZipInline Then
                                 SubmitJob(follow, choice, answer)
                             Else
                                 StartJob(Function() follow, choice)
                             End If
                         End If
                         RefreshStrip()
                         If Not outcome.Stopped Then outcome.Done?.Invoke()
                     End Sub
        If SevenZipInline Then
            finish(guarded())
            Return
        End If
        Dim running = Task.Run(guarded)
        If endsWithWindow Then _sevenZipEnding.Add(Tuple.Create(job.Cancel, CType(running, Task)))
        running.ContinueWith(Sub(t) Dispatcher.BeginInvoke(Sub() finish(t.Result)))
    End Sub

    ' What one 7-Zip call that did not end well says; Nothing for one that did.
    Private Function ProblemOfSevenZip(done As SevenZipResult, archive As String) As String
        If done.Ok OrElse done.Cancelled Then Return Nothing
        Return TF("arc.7z.failed", Path.GetFileName(archive) & ": " & done.Problem)
    End Function

    Private Shared Function NewStaging(folder As String) As String
        Return Path.Combine(folder, ".filedo-extract-" & Guid.NewGuid().ToString("N").Substring(0, 8))
    End Function

    Private Shared Sub DropFolder(folder As String)
        Try
            If Directory.Exists(folder) Then Directory.Delete(folder, True)
        Catch
        End Try
    End Sub

    ' The FileDO steps that bring extracted items from a staging folder into the target. A file already
    ' there is kept; replace sends it to the Recycle Bin first. "planned" holds what earlier staging
    ' folders of the same job bring.
    Private Shared Sub AddMoveSteps(plan As RunPlan, staging As String, items As List(Of String), target As String,
                                    replace As Boolean, planned As HashSet(Of String))
        If replace Then
            Dim clashes As New List(Of String)()
            For Each file In Directory.EnumerateFiles(staging, "*", SearchOption.AllDirectories)
                Dim there = Path.Combine(target, Path.GetRelativePath(staging, file))
                If IO.File.Exists(there) OrElse planned.Contains(there) Then clashes.Add(there)
                planned.Add(there)
            Next
            If clashes.Count > 0 Then
                Dim drop As New List(Of String) From {"delete"}
                drop.AddRange(clashes)
                drop.Add("--yes")
                plan.Steps.Add(drop.ToArray())
            End If
        End If
        If items.Count > 0 Then
            Dim move As New List(Of String) From {"move"}
            move.AddRange(items)
            move.AddRange({"to", target, "--yes", "--on-conflict", "keep"})
            plan.Steps.Add(move.ToArray())
        End If
        plan.Steps.Add({"delete", staging, "--yes", "--permanent"})
    End Sub

    ' F5 out of a 7-Zip archive: into a staging folder in the destination, then FileDO moves them up.
    Friend Sub ExtractSevenZip(archive As String, inner As String, names As List(Of String), destination As String)
        StartSevenZipJob(TF("arc.run.extract", ItemsText(names), destination), archive, True,
            Function(token)
                Dim staging = NewStaging(destination)
                Directory.CreateDirectory(staging)
                Dim done = SevenZip.Extract(archive, names.Select(Function(n) Places.EntryOf(inner, n)), staging, token, SevenZip.JobLimit)
                If Not done.Ok Then
                    DropFolder(staging)
                    Return New SevenZipOutcome() With {.Stopped = done.Cancelled, .Problem = ProblemOfSevenZip(done, archive)}
                End If
                Dim items = names.Select(Function(n) Path.Combine(staging, inner.Replace("/"c, "\"c), n)).
                    Where(Function(p) File.Exists(p) OrElse Directory.Exists(p)).ToList()
                Dim plan As New RunPlan() With {.Kind = RunKind.Extract, .Destination = destination}
                plan.Sources.AddRange(names.Select(Function(n) Path.Combine(archive, inner.Replace("/"c, "\"c), n)))
                AddMoveSteps(plan, staging, items, destination, False, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
                Return New SevenZipOutcome() With {.Follow = plan,
                    .Problem = If(items.Count = names.Count, Nothing, TF("arc.7z.warnings", destination))}
            End Function)
    End Sub

    ' F5 into an open 7z or tar: files are added; a name already there is kept.
    Friend Sub AddSevenZip(archive As String, inner As String, files As List(Of String))
        StartSevenZipJob(TF("arc.run.add", ItemsText(files), Path.GetFileName(archive)), archive, True,
            Function(token)
                Dim errorCode = 0
                Dim entries = ArchivePlace.Current.Entries(archive, token, errorCode)
                If entries Is Nothing Then
                    Return New SevenZipOutcome() With {.Stopped = token.IsCancellationRequested, .Problem = CommanderText.T("arc.unreadable", LanguageCode)}
                End If
                Dim there As New HashSet(Of String)(entries.Select(Function(e) e.Path), StringComparer.OrdinalIgnoreCase)
                Dim todo = files.Where(Function(f) Not there.Contains(Places.EntryOf(inner, Path.GetFileName(f)))).ToList()
                Dim kept = files.Except(todo).Select(Function(f) Path.GetFileName(f)).ToList()
                Dim note = If(kept.Count = 0, Nothing, TF("arc.kept", String.Join(", ", kept)))
                If todo.Count = 0 Then Return New SevenZipOutcome() With {.Note = note}
                Dim staging As String = Nothing
                Dim temp = archive & ".tmp"
                Dim tempWasThere = File.Exists(temp)
                Try
                    Dim names = todo
                    If inner.Length > 0 Then
                        ' 7-Zip names an entry by its relative path: the files are copied into that shape.
                        staging = Path.Combine(CommanderTemp.Root, "add-" & Guid.NewGuid().ToString("N").Substring(0, 8))
                        Dim folder = Path.Combine(staging, inner.Replace("/"c, "\"c))
                        Directory.CreateDirectory(folder)
                        For Each f In todo
                            token.ThrowIfCancellationRequested()
                            File.Copy(f, Path.Combine(folder, Path.GetFileName(f)))
                        Next
                        names = New List(Of String) From {inner.Split("/"c)(0)}
                    End If
                    Dim done = SevenZip.Run(SevenZip.AddArgs(archive, SevenZip.NewList(names)), token, SevenZip.JobLimit, staging)
                    If Not done.Ok AndAlso Not tempWasThere AndAlso File.Exists(temp) Then File.Delete(temp)
                    Return New SevenZipOutcome() With {.Stopped = done.Cancelled, .Problem = ProblemOfSevenZip(done, archive), .Note = note}
                Finally
                    If staging IsNot Nothing Then DropFolder(staging)
                End Try
            End Function)
    End Sub

    ' Alt+P with 7-Zip: a new .7z at the highest level; move: the sources go to the Recycle Bin only after
    ' the archive passed its test.
    Friend Sub PackSevenZip(sources As List(Of String), archive As String, move As Boolean, Optional options As ArchivePackOptions = Nothing)
        Dim packOptions = If(options, New ArchivePackOptions() With {.Format = "7z", .Compression = 9})
        Dim decision = ArchivePackRoutes.Resolve(packOptions, SevenZip.Found IsNot Nothing)
        If Not decision.Accepted OrElse decision.Route <> ArchivePackRoute.SevenZip Then
            ShowNote(ActiveHost, TT(If(decision.Reason = "7zip-unavailable", "arc.pack.unavailable", "arc.pack.invalid")))
            Return
        End If
        If PackOutputExists(archive) Then
            ShowNote(ActiveHost, TF("arc.exists", Path.GetFileName(archive)))
            Return
        End If
        StartSevenZipJob(TF(If(move, "arc.run.packMove", "arc.run.pack"), ItemsText(sources), Path.GetFileName(archive)), archive, False,
            Function(token)
                Dim destDir = Path.GetDirectoryName(archive)
                Dim fileName = Path.GetFileName(archive)
                Dim staging = NewPackStaging(destDir)
                Try
                    Directory.CreateDirectory(staging)
                    Dim stagedArchive = Path.Combine(staging, fileName)
                    Dim done = SevenZip.Run(SevenZip.PackArgs(packOptions, stagedArchive, SevenZip.NewList(sources)), token, SevenZip.JobLimit,
                                            privateInput:=packOptions.Password)
                    If done.Warnings OrElse Not done.Ok Then
                        Dim problem = If(done.Warnings, TF("arc.7z.warnings", fileName), ProblemOfSevenZip(done, archive))
                        Return New SevenZipOutcome() With {.Stopped = done.Cancelled, .Problem = problem}
                    End If
                    Dim produced = StagedPackOutputs(staging, fileName)
                    If produced.Count = 0 Then
                        Return New SevenZipOutcome() With {.Stopped = token.IsCancellationRequested, .Problem = TF("arc.7z.failed", fileName & ": no archive output")}
                    End If
                    If move Then
                        Dim tested = SevenZip.Run(SevenZip.TestArgs(produced(0), packOptions.Password IsNot Nothing), token, SevenZip.JobLimit, privateInput:=packOptions.Password)
                        If tested.Warnings OrElse Not tested.Ok Then
                            Dim testProblem = If(tested.Warnings, TF("arc.7z.warnings", fileName), ProblemOfSevenZip(tested, archive))
                            Return New SevenZipOutcome() With {.Stopped = tested.Cancelled, .Problem = testProblem}
                        End If
                    End If
                    If token.IsCancellationRequested Then Return New SevenZipOutcome() With {.Stopped = True}
                    If PackOutputExists(archive) Then Return New SevenZipOutcome() With {.Problem = TF("arc.exists", fileName)}
                    Dim committed As New List(Of String)()
                    Try
                        For Each stagedFile In produced
                            If token.IsCancellationRequested Then
                                RollbackCommitted(committed)
                                Return New SevenZipOutcome() With {.Stopped = True}
                            End If
                            Dim finalPath = Path.Combine(destDir, Path.GetFileName(stagedFile))
                            File.Move(stagedFile, finalPath, overwrite:=False)
                            committed.Add(finalPath)
                        Next
                    Catch ex As Exception
                        RollbackCommitted(committed)
                        Dim problem = If(PackOutputExists(archive), TF("arc.exists", fileName), TF("arc.7z.failed", ex.Message))
                        Return New SevenZipOutcome() With {.Problem = problem}
                    End Try
                    Return New SevenZipOutcome() With {.Follow = If(move, RunPlanner.Delete(sources, False), Nothing)}
                Finally
                    DropFolder(staging)
                End Try
            End Function)
    End Sub

    Private Shared Function NewPackStaging(folder As String) As String
        Return Path.Combine(folder, ".filedo-pack-" & Guid.NewGuid().ToString("N").Substring(0, 8))
    End Function

    Private Shared Function IsVolumePart(partFile As String, fileName As String) As Boolean
        Dim stem = fileName & "."
        Dim partName = Path.GetFileName(partFile)
        If partName.Length < stem.Length + 3 OrElse Not partName.StartsWith(stem, StringComparison.OrdinalIgnoreCase) Then Return False
        Dim suffix = partName.Substring(stem.Length)
        Return suffix.All(Function(ch) ch >= "0"c AndAlso ch <= "9"c)
    End Function

    Private Shared Function StagedPackOutputs(staging As String, fileName As String) As List(Of String)
        Dim outputs As New List(Of String)()
        Dim whole = Path.Combine(staging, fileName)
        If File.Exists(whole) Then outputs.Add(whole)
        Dim parts = Directory.EnumerateFiles(staging, fileName & ".*").Where(
            Function(partFile) IsVolumePart(partFile, fileName)).OrderBy(Function(partFile) partFile, StringComparer.OrdinalIgnoreCase)
        outputs.AddRange(parts)
        Return outputs
    End Function

    Private Shared Sub RollbackCommitted(committed As List(Of String))
        For Each path In committed
            Try
                If File.Exists(path) Then File.Delete(path)
            Catch
            End Try
        Next
    End Sub

    Private Shared Function PackOutputExists(archive As String) As Boolean
        If File.Exists(archive) OrElse Directory.Exists(archive) OrElse File.Exists(archive & ".tmp") Then Return True
        Try
            Dim fileName = Path.GetFileName(archive)
            Return Directory.EnumerateFiles(Path.GetDirectoryName(archive), fileName & ".*").Any(
                Function(partFile) IsVolumePart(partFile, fileName))
        Catch
            Return True
        End Try
    End Function

    ' Unpack: into a new folder per archive directly, else through staging folders and one FileDO job.
    Friend Sub UnpackSevenZip(archives As List(Of String), target As String, intoOwnFolder As Boolean, replace As Boolean)
        StartSevenZipJob(TF("arc.run.unpack", ItemsText(archives), target), archives(0), True,
            Function(token)
                Dim plan As New RunPlan() With {.Kind = RunKind.Extract, .Destination = target}
                plan.Sources.AddRange(archives)
                Dim planned As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                Dim problems As New List(Of String)()
                For Each a In archives
                    If token.IsCancellationRequested Then Exit For
                    Dim into = If(intoOwnFolder, ArchivePlans.FreeName(target, Path.GetFileNameWithoutExtension(a), ""), NewStaging(target))
                    Directory.CreateDirectory(into)
                    Dim done = SevenZip.Extract(a, Nothing, into, token, SevenZip.JobLimit)
                    If Not done.Ok Then
                        DropFolder(into)
                        If Not done.Cancelled Then problems.Add(ProblemOfSevenZip(done, a))
                    ElseIf Not intoOwnFolder Then
                        AddMoveSteps(plan, into, Directory.EnumerateFileSystemEntries(into).ToList(), target, replace, planned)
                    End If
                Next
                Return New SevenZipOutcome() With {.Stopped = token.IsCancellationRequested,
                    .Problem = If(problems.Count = 0, Nothing, String.Join("; ", problems)),
                    .Follow = If(plan.Steps.Count = 0, Nothing, plan)}
            End Function)
    End Sub

    Friend Sub TestSevenZip(archives As List(Of String))
        StartSevenZipJob(TF("arc.run.test", ItemsText(archives)), archives(0), True,
            Function(token)
                Dim problems As New List(Of String)()
                For Each a In archives
                    If token.IsCancellationRequested Then Exit For
                    Dim done = SevenZip.Run(SevenZip.TestArgs(a), token, SevenZip.JobLimit)
                    If Not done.Ok AndAlso Not done.Cancelled Then problems.Add(ProblemOfSevenZip(done, a))
                Next
                Return New SevenZipOutcome() With {.Stopped = token.IsCancellationRequested,
                    .Problem = If(problems.Count = 0, Nothing, String.Join("; ", problems))}
            End Function)
    End Sub
End Class
