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

    Private NotInheritable Class FakeClipboardAccess
        Implements Sza.ClipboardGuard.IClipboardAccess

        Public Property OpenResult As Boolean = True
        Public Property EmptyResult As Boolean = True
        Public Property SetResult As Boolean = True
        Public ReadOnly Events As New List(Of String)()
        Public ReadOnly Payloads As New List(Of KeyValuePair(Of UInteger, Byte()))()
        Public Property OpenCount As Integer
        Public Property CloseCount As Integer

        Public Function Open() As Boolean Implements Sza.ClipboardGuard.IClipboardSession.Open
            OpenCount += 1
            Events.Add("open")
            Return OpenResult
        End Function

        Public Sub Close() Implements Sza.ClipboardGuard.IClipboardSession.Close
            CloseCount += 1
            Events.Add("close")
        End Sub

        Public Function Sequence() As UInteger Implements Sza.ClipboardGuard.IClipboardSession.Sequence
            Return 1UI
        End Function

        Public Function CountFormats() As Integer Implements Sza.ClipboardGuard.IClipboardReader.CountFormats
            Return 0
        End Function

        Public Function IsAvailable(format As UInteger) As Boolean Implements Sza.ClipboardGuard.IClipboardReader.IsAvailable
            Return False
        End Function

        Public Function Read(format As UInteger, maxBytes As Integer, ByRef data As Byte()) As Sza.ClipboardGuard.ClipboardReadStatus Implements Sza.ClipboardGuard.IClipboardReader.Read
            data = Nothing
            Return Sza.ClipboardGuard.ClipboardReadStatus.Failed
        End Function

        Public Function Empty() As Boolean Implements Sza.ClipboardGuard.IClipboardWriter.Empty
            Events.Add("empty")
            Return EmptyResult
        End Function

        Public Function SetData(format As UInteger, data As Byte()) As Boolean Implements Sza.ClipboardGuard.IClipboardWriter.SetData
            Events.Add("set")
            Payloads.Add(New KeyValuePair(Of UInteger, Byte())(format, data))
            Return SetResult
        End Function
    End Class

    Private Sub CheckClipboardRetryAndClose()
        Const sample = "C:\Work\My Folder"
        Dim wantBytes = Encoding.Unicode.GetBytes(sample & ControlChars.NullChar)
        Dim okAccess As New FakeClipboardAccess()
        Dim okRes = Sza.ClipboardGuard.ClipboardExchangeWriter.WriteReceivedText(okAccess, Encoding.UTF8.GetBytes(sample))
        Check("launch:clipboard-retry-and-close",
              AssistantLauncher.ClipboardOpenAttempts = 12 AndAlso
              AssistantLauncher.ClipboardRetryDelayMs = 15 AndAlso
              Sza.ClipboardGuard.Win32Clipboard.UnicodeBytes(sample).SequenceEqual(wantBytes) AndAlso
              okRes.Succeeded AndAlso Not okRes.ClipboardFailed AndAlso
              okRes.Outcome = Sza.ClipboardGuard.ClipboardHandoffOutcome.Succeeded AndAlso
              okAccess.OpenCount = 1 AndAlso okAccess.CloseCount = 1 AndAlso
              okAccess.Payloads.Count = 1 AndAlso
              okAccess.Payloads(0).Key = Sza.ClipboardGuard.ClipboardFormats.CfUnicodeText AndAlso
              okAccess.Payloads(0).Value.SequenceEqual(wantBytes) AndAlso
              okAccess.Events.SequenceEqual({"open", "empty", "set", "close"}),
              $"retries={AssistantLauncher.ClipboardOpenAttempts}x{AssistantLauncher.ClipboardRetryDelayMs}ms events={String.Join(",", okAccess.Events)}")

        ' Busy clipboard returns ClipboardBusy without Empty/Set/Close.
        Dim busyAccess As New FakeClipboardAccess With {.OpenResult = False}
        Dim busyRes = Sza.ClipboardGuard.ClipboardExchangeWriter.WriteReceivedText(busyAccess, Encoding.UTF8.GetBytes(sample))
        ' Write failure still closes the clipboard unconditionally.
        Dim failAccess As New FakeClipboardAccess With {.SetResult = False}
        Dim failRes = Sza.ClipboardGuard.ClipboardExchangeWriter.WriteReceivedText(failAccess, Encoding.UTF8.GetBytes(sample))
        Dim logLine = Sza.ClipboardGuard.ClipboardLogHelper.FormatEvent("handoff", "text", wantBytes.Length, busyRes.FailureReason)
        Check("launch:clipboard-retry-exhausted",
              busyRes.ClipboardFailed AndAlso
              busyRes.FailureReason = Sza.ClipboardGuard.ClipboardFailureReason.ClipboardBusy AndAlso
              busyRes.Outcome = Sza.ClipboardGuard.ClipboardHandoffOutcome.ClipboardFailed AndAlso
              busyAccess.CloseCount = 0 AndAlso busyAccess.Events.SequenceEqual({"open"}) AndAlso
              failRes.ClipboardFailed AndAlso
              failRes.FailureReason = Sza.ClipboardGuard.ClipboardFailureReason.WriteFailed AndAlso
              failAccess.Events.SequenceEqual({"open", "empty", "set", "close"}) AndAlso
              logLine = "op=handoff kind=text size=xs outcome=ClipboardBusy" AndAlso
              Not logLine.Contains(sample),
              $"busy={busyRes.FailureReason} fail={failRes.FailureReason} log={logLine}")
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
