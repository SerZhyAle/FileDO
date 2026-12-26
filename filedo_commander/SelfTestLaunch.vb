Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Text

' The launch primitives' part of filedo_commander.exe --selftest (FILEDO-0740).
' Fake seams answer from the scratch folder only: nothing is started and the
' real clipboard is never touched.
Friend Module SelfTestLaunch

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private NotInheritable Class FakeStarter
        Implements IProcessStarter

        Public ReadOnly Started As New List(Of ProcessStartInfo)()
        Public Property FailWith As Exception

        Public Sub Start(info As ProcessStartInfo) Implements IProcessStarter.Start
            If FailWith IsNot Nothing Then Throw FailWith
            Started.Add(New ProcessStartInfo(info.FileName, info.Arguments) With {
                .WorkingDirectory = info.WorkingDirectory,
                .UseShellExecute = info.UseShellExecute,
                .CreateNoWindow = info.CreateNoWindow})
        End Sub
    End Class

    Private NotInheritable Class FakeClipboard
        Implements IClipboardWriter

        Public ReadOnly Writes As New List(Of String)()
        Public Property FailWith As Exception

        Public Sub WriteText(text As String) Implements IClipboardWriter.WriteText
            If FailWith IsNot Nothing Then Throw FailWith
            Writes.Add(text)
        End Sub
    End Class

    Private Function FakeExe(dir As String, exe As String) As String
        Directory.CreateDirectory(dir)
        Dim p = Path.Combine(dir, exe)
        File.WriteAllBytes(p, Array.Empty(Of Byte)())
        Return p
    End Function

    Private Function TerminalFound(exePath As String, Optional stalePin As Boolean = False) As FoundAssistant
        Dim known As New KnownAssistant With {.Key = "launch-term", .Name = "LaunchTerm",
            .Kind = AssistantKind.Terminal, .ExeNames = {"launch-term.exe"}}
        Dim found As New FoundAssistant With {.Assistant = known}
        If Not String.IsNullOrEmpty(exePath) Then
            Dim copy As New AssistantCopy With {.Path = exePath, .Source = CopySource.PathDir, .Callable = True}
            found.Copies.Add(copy)
            found.InUse = copy
        End If
        found.StalePin = stalePin
        Return found
    End Function

    Private Function GuiFound(exePath As String, kind As AssistantKind, Optional aumid As String = Nothing) As FoundAssistant
        Dim known As New KnownAssistant With {.Key = "launch-gui", .Name = "LaunchGui",
            .Kind = kind, .ExeNames = {If(exePath, "launch-gui.exe")}}
        Dim found As New FoundAssistant With {.Assistant = known}
        Dim copy As New AssistantCopy With {.Path = If(exePath, ""), .Source = CopySource.PathDir,
            .Callable = True, .Aumid = If(aumid, "")}
        found.Copies.Add(copy)
        found.InUse = copy
        Return found
    End Function

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "launch")
        Directory.CreateDirectory(root)
        Dim work = Path.Combine(root, "work folder")
        Directory.CreateDirectory(work)
        CheckTerminalWorkingDir(root, work)
        CheckShimFixedInterpreter(root, work)
        CheckSpecialChars(root)
        CheckGuiPathArg(root, work)
        CheckGuiClipboard(root, work)
        CheckStaleRefused(root, work)
        CheckRelativeRefused(root, work)
        CheckCarriedRefused(root, work)
        CheckUnknownNoGuess(root, work)
        CheckNoHandoffBeforeAction(root)
        CheckClipboardRetryAndClose()
        CheckClipboardFailedAfterStart(root, work)
        CheckStartFailureLeavesClipboard(root, work)
    End Sub

    Private Sub CheckTerminalWorkingDir(root As String, work As String)
        Dim exe = FakeExe(Path.Combine(root, "term-bin"), "assist.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim result = New AssistantLauncher(starter, clipboard).LaunchFound(TerminalFound(exe), work)
        Dim started = starter.Started
        Check("launch:terminal-working-dir",
              result.Outcome = LaunchOutcome.Launched AndAlso started.Count = 1 AndAlso
              String.Equals(started(0).FileName, exe, StringComparison.OrdinalIgnoreCase) AndAlso
              String.Equals(started(0).WorkingDirectory, work, StringComparison.Ordinal) AndAlso
              started(0).Arguments = "" AndAlso Not started(0).UseShellExecute AndAlso
              clipboard.Writes.Count = 0,
              result.Outcome.ToString())
    End Sub

    Private Sub CheckShimFixedInterpreter(root As String, work As String)
        Dim shim = FakeExe(Path.Combine(root, "shim & %pct% bin"), "assist.cmd")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim result = New AssistantLauncher(starter, clipboard).LaunchFound(TerminalFound(shim), work)
        Dim started = starter.Started
        Dim wantArgs = "/d /s /c """ & ArgQuoting.EscapeArgForCmd(shim) & """"
        Check("launch:terminal-shim-fixed-interpreter",
              result.Outcome = LaunchOutcome.Launched AndAlso started.Count = 1 AndAlso
              started(0).FileName.EndsWith("cmd.exe", StringComparison.OrdinalIgnoreCase) AndAlso
              Path.IsPathFullyQualified(started(0).FileName) AndAlso
              Not String.Equals(started(0).FileName, shim, StringComparison.OrdinalIgnoreCase) AndAlso
              String.Equals(started(0).Arguments, wantArgs, StringComparison.Ordinal) AndAlso
              String.Equals(started(0).WorkingDirectory, work, StringComparison.Ordinal) AndAlso
              Not started(0).UseShellExecute AndAlso Not started(0).CreateNoWindow AndAlso
              clipboard.Writes.Count = 0,
              If(started.Count = 0, "nothing started", started(0).FileName & " " & started(0).Arguments))
    End Sub

    ' Windows file names cannot hold | < > " so those reach the start only
    ' through ArgQuoting.EscapeArg, the same builder both modes below use; the
    ' scratch folder carries every other special character of the contract.
    Private Sub CheckSpecialChars(root As String)
        Dim special = Path.Combine(root, "sp ace & (par) ^pct%_!'-_")
        Dim termExe = FakeExe(special, "assist.exe")
        Dim guiExe = FakeExe(Path.Combine(root, "gui-bin"), "editor.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim launcher As New AssistantLauncher(starter, clipboard)
        Dim term = launcher.LaunchFound(TerminalFound(termExe), special)
        Dim gui = launcher.LaunchFound(GuiFound(guiExe, AssistantKind.GuiPathArg), special)
        Check("launch:terminal-special-chars",
              term.Outcome = LaunchOutcome.Launched AndAlso
              String.Equals(starter.Started(0).WorkingDirectory, special, StringComparison.Ordinal) AndAlso
              gui.Outcome = LaunchOutcome.Launched AndAlso
              starter.Started(1).Arguments = ArgQuoting.EscapeArg(special) AndAlso
              clipboard.Writes.Count = 0,
              special)
    End Sub

    Private Sub CheckGuiPathArg(root As String, work As String)
        Dim exe = FakeExe(Path.Combine(root, "editor-bin"), "editor.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim result = New AssistantLauncher(starter, clipboard).LaunchFound(GuiFound(exe, AssistantKind.GuiPathArg), work)
        Dim started = starter.Started
        Check("launch:gui-path-arg",
              result.Outcome = LaunchOutcome.Launched AndAlso started.Count = 1 AndAlso
              String.Equals(started(0).FileName, exe, StringComparison.OrdinalIgnoreCase) AndAlso
              started(0).Arguments = ArgQuoting.EscapeArg(work) AndAlso
              Not started(0).UseShellExecute AndAlso clipboard.Writes.Count = 0,
              If(started.Count = 0, "nothing started", started(0).Arguments))
        Dim shim = FakeExe(Path.Combine(root, "editor-shim"), "code.cmd")
        Dim specialWork = Path.Combine(root, "my & (1) %OS% project")
        Directory.CreateDirectory(specialWork)
        Dim shimStarter As New FakeStarter()
        Dim shimClipboard As New FakeClipboard()
        Dim shimResult = New AssistantLauncher(shimStarter, shimClipboard).LaunchFound(GuiFound(shim, AssistantKind.GuiPathArg), specialWork)
        Dim wantShimArgs = "/d /s /c """ & ArgQuoting.JoinArgsForCmd({shim, specialWork}) & """"
        Check("launch:gui-path-arg-shim",
              shimResult.Outcome = LaunchOutcome.Launched AndAlso shimStarter.Started.Count = 1 AndAlso
              shimStarter.Started(0).FileName.EndsWith("cmd.exe", StringComparison.OrdinalIgnoreCase) AndAlso
              Path.IsPathFullyQualified(shimStarter.Started(0).FileName) AndAlso
              String.Equals(shimStarter.Started(0).Arguments, wantShimArgs, StringComparison.Ordinal) AndAlso
              Not shimStarter.Started(0).UseShellExecute AndAlso shimStarter.Started(0).CreateNoWindow AndAlso
              shimClipboard.Writes.Count = 0,
              If(shimStarter.Started.Count = 0, "nothing started", shimStarter.Started(0).Arguments))
    End Sub

    Private Sub CheckGuiClipboard(root As String, work As String)
        Dim exe = FakeExe(Path.Combine(root, "desk-bin"), "desk.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim launcher As New AssistantLauncher(starter, clipboard)
        Dim viaExe = launcher.LaunchFound(GuiFound(exe, AssistantKind.GuiClipboard), work)
        Dim viaAumid = launcher.LaunchCustom(Nothing, AssistantKind.GuiClipboard, work, "DeskPkg_abc!Desk")
        Check("launch:gui-clipboard-exact-text",
              viaExe.Outcome = LaunchOutcome.ClipboardCopied AndAlso
              viaAumid.Outcome = LaunchOutcome.ClipboardCopied AndAlso
              starter.Started.Count = 2 AndAlso
              starter.Started(0).Arguments = "" AndAlso
              String.Equals(starter.Started(0).FileName, exe, StringComparison.OrdinalIgnoreCase) AndAlso
              starter.Started(1).FileName.StartsWith(AssistantLauncher.AumidShellPrefix, StringComparison.Ordinal) AndAlso
              starter.Started(1).Arguments = "" AndAlso
              Not starter.Started(1).FileName.Contains(work) AndAlso
              clipboard.Writes.Count = 2 AndAlso
              clipboard.Writes.All(Function(w) String.Equals(w, work, StringComparison.Ordinal)),
              viaExe.Outcome.ToString() & "/" & viaAumid.Outcome.ToString())
    End Sub

    Private Sub CheckStaleRefused(root As String, work As String)
        Dim gone = Path.Combine(root, "gone", "assist.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim launcher As New AssistantLauncher(starter, clipboard)
        Dim pinned = launcher.LaunchFound(TerminalFound(gone, True), work)
        Dim missing = launcher.LaunchFound(TerminalFound(Path.Combine(root, "never", "assist.exe")), work)
        Check("launch:stale-refused",
              pinned.Outcome = LaunchOutcome.RefusedStale AndAlso
              missing.Outcome = LaunchOutcome.RefusedStale AndAlso
              starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
              pinned.Outcome.ToString() & "/" & missing.Outcome.ToString())
    End Sub

    Private Sub CheckRelativeRefused(root As String, work As String)
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim launcher As New AssistantLauncher(starter, clipboard)
        Dim relative = launcher.LaunchFound(TerminalFound(Path.Combine("rel", "assist.exe")), work)
        Dim here = Directory.GetCurrentDirectory()
        Dim relativeFolderOutcome As LaunchOutcome = LaunchOutcome.Launched
        Try
            FakeExe(Path.Combine(root, "rel-folder"), "assist.exe")
            Directory.SetCurrentDirectory(root)
            Dim normalized As String = Nothing
            Dim refusal = AssistantLauncher.ValidateFolder(Path.Combine("rel-folder"), normalized)
            If refusal.HasValue Then relativeFolderOutcome = refusal.Value
        Finally
            Directory.SetCurrentDirectory(here)
        End Try
        Check("launch:relative-refused",
              relative.Outcome = LaunchOutcome.RefusedRelative AndAlso
              relativeFolderOutcome = LaunchOutcome.RefusedRelative AndAlso
              starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
              relative.Outcome.ToString() & "/" & relativeFolderOutcome.ToString())
    End Sub

    Private Sub CheckCarriedRefused(root As String, work As String)
        Dim dir = Path.Combine(root, "carry-bin")
        Dim exe = FakeExe(dir, "carry.exe")
        File.WriteAllBytes(Path.Combine(dir, "carry.carried"), Array.Empty(Of Byte)())
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim result = New AssistantLauncher(starter, clipboard).LaunchFound(TerminalFound(exe), work)
        Check("launch:carried-refused",
              result.Outcome = LaunchOutcome.RefusedCarried AndAlso
              starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
              result.Outcome.ToString())
    End Sub

    Private Sub CheckUnknownNoGuess(root As String, work As String)
        Dim exe = FakeExe(Path.Combine(root, "unknown-bin"), "mystery.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim launcher As New AssistantLauncher(starter, clipboard)
        Dim noFound = launcher.LaunchFound(Nothing, work)
        Dim noTarget = launcher.LaunchCustom("   ", AssistantKind.GuiPathArg, work)
        Dim badKind = launcher.LaunchCustom(exe, CType(0, AssistantKind), work)
        Check("launch:unknown-no-guess",
              noFound.Outcome = LaunchOutcome.RefusedUnknown AndAlso
              noTarget.Outcome = LaunchOutcome.RefusedUnknown AndAlso
              badKind.Outcome = LaunchOutcome.RefusedUnknown AndAlso
              starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
              noFound.Outcome.ToString() & "/" & noTarget.Outcome.ToString() & "/" & badKind.Outcome.ToString())
    End Sub

    ' Validation takes no seams by construction: the only calls below cannot
    ' reach the starter or the clipboard, whatever they return.
    Private Sub CheckNoHandoffBeforeAction(root As String)
        Dim work = Path.Combine(root, "work folder")
        Directory.CreateDirectory(work)
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard()
        Dim good As String = Nothing
        Dim goodRefusal = AssistantLauncher.ValidateFolder(work, good)
        Dim bad As String = Nothing
        Dim badRefusal = AssistantLauncher.ValidateFolder(Path.Combine(root, "missing"), bad)
        Check("launch:no-handoff-before-action",
              Not goodRefusal.HasValue AndAlso String.Equals(good, work, StringComparison.Ordinal) AndAlso
              badRefusal.HasValue AndAlso badRefusal.Value = LaunchOutcome.RefusedStale AndAlso
              bad Is Nothing AndAlso starter.Started.Count = 0 AndAlso clipboard.Writes.Count = 0,
              If(goodRefusal.HasValue, goodRefusal.Value.ToString(), good))
    End Sub

    Private Sub CheckClipboardRetryAndClose()
        Dim openCalls As Integer = 0
        Dim closeCalls As Integer = 0
        Dim destroyCalls As Integer = 0
        Dim events As New List(Of String)()
        Dim sleeps As New List(Of Integer)()
        Dim written As Byte() = Nothing
        Dim ops As New AssistantClipboardOps With {
            .CreateOwner = Function()
                               events.Add("create")
                               Return New IntPtr(42)
                           End Function,
            .DestroyOwner = Sub(h)
                                destroyCalls += 1
                                events.Add("destroy")
                            End Sub,
            .Open = Function(h)
                        openCalls += 1
                        Return openCalls >= 4
                    End Function,
            .Close = Sub()
                         closeCalls += 1
                         events.Add("close")
                     End Sub,
            .Empty = Function()
                         events.Add("empty")
                         Return True
                     End Function,
            .SetUnicodeText = Function(b)
                                  written = b
                                  events.Add("set")
                                  Return True
                              End Function,
            .Sleep = Sub(ms) sleeps.Add(ms)
        }
        Const sample = "C:\Work\My Folder"
        ProductionClipboardWriter.WriteTextWithOps(sample, ops)
        Dim wantBytes = Encoding.Unicode.GetBytes(sample & ControlChars.NullChar)
        Check("launch:clipboard-retry-and-close",
              openCalls = 4 AndAlso closeCalls = 1 AndAlso destroyCalls = 1 AndAlso
              sleeps.Count = 3 AndAlso sleeps.All(Function(ms) ms = AssistantLauncher.ClipboardRetryDelayMs) AndAlso
              written IsNot Nothing AndAlso written.SequenceEqual(wantBytes) AndAlso
              events.SequenceEqual({"create", "empty", "set", "close", "destroy"}),
              $"open={openCalls} close={closeCalls} sleeps={sleeps.Count}")

        ' Exhausted 12 x 15 ms retry throws without Empty/Set/Close and still destroys owner.
        Dim exhaustOpens As Integer = 0
        Dim exhaustSleeps As New List(Of Integer)()
        Dim exhaustClosed As Boolean = False
        Dim exhaustDestroyed As Boolean = False
        Dim exhaustThrew As Boolean = False
        Dim exhaustOps As New AssistantClipboardOps With {
            .CreateOwner = Function() New IntPtr(7),
            .DestroyOwner = Sub(h) exhaustDestroyed = True,
            .Open = Function(h)
                        exhaustOpens += 1
                        Return False
                    End Function,
            .Close = Sub() exhaustClosed = True,
            .Empty = Function() True,
            .SetUnicodeText = Function(b) True,
            .Sleep = Sub(ms) exhaustSleeps.Add(ms)
        }
        Try
            ProductionClipboardWriter.WriteTextWithOps(sample, exhaustOps)
        Catch
            exhaustThrew = True
        End Try

        ' Failure inside SetUnicodeText still runs Close before DestroyOwner.
        Dim failEvents As New List(Of String)()
        Dim setThrew As Boolean = False
        Dim failOps As New AssistantClipboardOps With {
            .CreateOwner = Function() New IntPtr(9),
            .DestroyOwner = Sub(h) failEvents.Add("destroy"),
            .Open = Function(h) True,
            .Close = Sub() failEvents.Add("close"),
            .Empty = Function() True,
            .SetUnicodeText = Function(b) False,
            .Sleep = Sub(ms)
                     End Sub
        }
        Try
            ProductionClipboardWriter.WriteTextWithOps(sample, failOps)
        Catch
            setThrew = True
        End Try
        Check("launch:clipboard-retry-exhausted",
              exhaustThrew AndAlso exhaustOpens = AssistantLauncher.ClipboardOpenAttempts AndAlso
              exhaustSleeps.Count = AssistantLauncher.ClipboardOpenAttempts - 1 AndAlso
              Not exhaustClosed AndAlso exhaustDestroyed AndAlso
              setThrew AndAlso failEvents.SequenceEqual({"close", "destroy"}),
              $"opens={exhaustOpens} sleeps={exhaustSleeps.Count} failEvents={String.Join(",", failEvents)}")
    End Sub

    Private Sub CheckClipboardFailedAfterStart(root As String, work As String)
        Dim exe = FakeExe(Path.Combine(root, "desk-clipfail"), "desk.exe")
        Dim starter As New FakeStarter()
        Dim clipboard As New FakeClipboard() With {.FailWith = New InvalidOperationException("locked")}
        Dim result = New AssistantLauncher(starter, clipboard).LaunchFound(GuiFound(exe, AssistantKind.GuiClipboard), work)
        Check("launch:clipboard-failed-after-start",
              result.Outcome = LaunchOutcome.ClipboardFailed AndAlso
              String.Equals(result.Detail, work, StringComparison.Ordinal) AndAlso
              starter.Started.Count = 1 AndAlso clipboard.Writes.Count = 0,
              result.Outcome.ToString() & ":" & result.Detail)
    End Sub

    Private Sub CheckStartFailureLeavesClipboard(root As String, work As String)
        Dim exe = FakeExe(Path.Combine(root, "desk-startfail"), "desk.exe")
        Dim starter As New FakeStarter() With {.FailWith = New InvalidOperationException("boom")}
        Dim clipboard As New FakeClipboard()
        Dim launcher As New AssistantLauncher(starter, clipboard)
        Dim viaExe = launcher.LaunchFound(GuiFound(exe, AssistantKind.GuiClipboard), work)
        Dim viaAumid = launcher.LaunchCustom(Nothing, AssistantKind.GuiClipboard, work, "DeskPkg_abc!Desk")
        Check("launch:start-failure-leaves-clipboard",
              viaExe.Outcome = LaunchOutcome.RefusedStartFailed AndAlso
              viaAumid.Outcome = LaunchOutcome.RefusedStartFailed AndAlso
              clipboard.Writes.Count = 0,
              viaExe.Outcome.ToString() & "/" & viaAumid.Outcome.ToString() & " writes=" & clipboard.Writes.Count)
    End Sub
End Module
