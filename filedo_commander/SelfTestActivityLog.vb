Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' FILEDO-1321: the activity log model. Also run alone by tests/check-commander-activity-log.ps1.
Public Module SelfTestActivityLog

    Private ReadOnly Names As String() = {"C:\Private\Taxes", "secret-report.docx", "photo-of-anna.jpg", "example.invalid/inbox", "hunter2"}

    Public Sub Run()
        Dim folder = Path.Combine(Path.GetTempPath(), "filedo-log-" & Guid.NewGuid().ToString("N"))
        Directory.CreateDirectory(folder)
        Try
            Rows(folder)
            ViewRows(Path.Combine(folder, "view"))
        Finally
            Directory.Delete(folder, True)
        End Try
    End Sub

    Private Sub Rows(root As String)
        Dim day = New DateTime(2026, 12, 20, 12, 0, 0)
        Dim clock As Func(Of DateTime) = Function() day
        Dim word As String = Nothing
        Dim logs = ActivityLog.FolderFor(root)
        Dim log As New ActivityLog(logs, Function() word, clock)

        SelfTest.Check("log:default-off", ActivityLog.ModeOf(Nothing) = LogMode.Off AndAlso ActivityLog.ModeOf("loud") = LogMode.Off AndAlso
                       ActivityLog.KeepDaysOf(0) = 0 AndAlso ActivityLog.KeepDaysOf(-4) = 0 AndAlso ActivityLog.KeepDaysOf(9999) = 3650)
        SelfTest.Check("log:folder-beside-temp-settings", logs = Path.Combine(root, "logs"))
        AddAll(log)
        log.Flush()
        SelfTest.Check("log:off-creates-nothing", Not Directory.Exists(logs))

        word = "basic"
        AddAll(log)
        log.Flush()
        Dim text = File.ReadAllText(log.Files().Single())
        SelfTest.Check("log:basic-lines", text.Contains(" action action=files.copy") AndAlso text.Contains(" action=user") AndAlso
                       text.Contains(" run-end kind=copy items=25 result=done seconds=1.5"), text)
        SelfTest.Check("log:basic-no-names", Names.All(Function(n) Not text.Contains(n)) AndAlso Not text.Contains("MyTool"), text)

        word = "full"
        day = day.AddDays(1)
        AddAll(log)
        log.Flush()
        text = File.ReadAllText(log.Files().Last())
        SelfTest.Check("log:full-names", Names.Take(4).All(Function(n) text.Contains(n)) AndAlso text.Contains(" of=25"), text)
        SelfTest.Check("log:no-password", Not text.Contains("hunter2") AndAlso text.Contains(ActivityLog.PasswordMarker), text)

        day = day.AddDays(1)
        AddAll(log)
        day = day.AddDays(1)
        AddAll(log)
        Dim errors = Path.Combine(root, ActivityLog.ErrorsFileName)
        File.WriteAllText(errors, "crash")
        File.SetLastWriteTime(errors, New DateTime(2026, 12, 20, 1, 0, 0))
        Dim foreign = Path.Combine(logs, "activity-notes.log")
        File.WriteAllText(foreign, "mine")
        SelfTest.Check("log:files", Not log.Files().Contains(foreign))
        SelfTest.Check("log:trim-keeps-the-day", log.TrimBefore(New DateTime(2026, 12, 21, 23, 0, 0)) AndAlso
                       log.Files().Count = 3 AndAlso Not File.Exists(errors))
        SelfTest.Check("log:auto-clean-off", log.AutoClean(0) AndAlso log.Files().Count = 3)
        SelfTest.Check("log:auto-clean", log.AutoClean(1) AndAlso log.Files().Count = 2)

        ' Two writers, one folder, with a clear between.
        Dim other As New ActivityLog(logs, Function() word, clock)
        Parallel.For(0, 200, Sub(i)
                                 Dim writer = If(i Mod 2 = 0, log, other)
                                 writer.Add(New ActivityEvent() With {.Name = "start"})
                             End Sub)
        log.Flush()
        other.Flush()
        SelfTest.Check("log:two-writers", File.ReadAllLines(log.Files().Last()).Where(Function(l) l.EndsWith(" start")).Count() >= 200)

        File.WriteAllText(errors, "crash")
        SelfTest.Check("log:clear", log.Clear() AndAlso log.Files().Count = 0 AndAlso Not File.Exists(errors) AndAlso File.Exists(foreign))

        Dim small As New ActivityLog(logs, Function() word, clock, 200)
        Dim second As New ActivityLog(logs, Function() word, clock, 200)
        For i = 1 To 20
            small.Add(New ActivityEvent() With {.Name = "start"})
            second.Add(New ActivityEvent() With {.Name = "start"})
        Next
        small.Flush()
        second.Flush()
        Dim lines = File.ReadAllLines(small.Files().Single())
        SelfTest.Check("log:size-limit", lines.Where(Function(l) l = ActivityLog.ClosingLine).Count() = 1 AndAlso
                       lines.Last() = ActivityLog.ClosingLine AndAlso New FileInfo(small.Files().Single()).Length < 300)
    End Sub

    ' FILEDO-1323: what the logs part of the window shows.
    Private Sub ViewRows(folder As String)
        Directory.CreateDirectory(folder)
        SelfTest.Check("log-view:five-languages", StatisticsTexts.Missing().Count = 0, String.Join(" ", StatisticsTexts.Missing()))
        Dim files = {"activity-2026-12-19.log", "activity-2026-12-20.log", "activity-2026-12-21.log"}.Select(Function(n) Path.Combine(folder, n)).ToList()
        For i = 0 To files.Count - 1
            File.WriteAllText(files(i), New String("x"c, i + 1))
        Next
        Dim sizeText As Func(Of Long, String) = Function(bytes) bytes & " B"
        Dim rows = LogView.Rows(files.Append(Path.Combine(folder, "activity-2026-12-22.log")), sizeText)
        SelfTest.Check("log-view:newest-first-with-sizes", rows.Select(Function(r) r.ToString()).SequenceEqual(
                       {"2026-12-21: 3 B", "2026-12-20: 2 B", "2026-12-19: 1 B"}), String.Join("|", rows))
        SelfTest.Check("log-view:trim", LogView.TrimDays(rows).SequenceEqual({"2026-12-21", "2026-12-20"}) AndAlso
                       LogView.FilesBefore(rows, "2026-12-21") = 2 AndAlso LogView.TrimDays(New List(Of LogView.Row)()).Count = 0)
        SelfTest.Check("log-view:empty", LogView.Rows(New List(Of String)(), sizeText).Count = 0 AndAlso
                       LogView.EmptyReason(LogMode.Off, "en") <> LogView.EmptyReason(LogMode.Basic, "en") AndAlso
                       LogView.EmptyReason(LogMode.Full, "en") = LogView.EmptyReason(LogMode.Basic, "en"))
        SelfTest.Check("log-view:day-limits", LogView.KeepDaysFromText("", 0) = 30 AndAlso LogView.KeepDaysFromText("abc", 7) = 7 AndAlso
                       LogView.KeepDaysFromText("0", 7) = 1 AndAlso LogView.KeepDaysFromText("-5", 7) = 1 AndAlso
                       LogView.KeepDaysFromText("9999", 7) = 3650 AndAlso LogView.KeepDaysFromText(" 45 ", 0) = 45)
    End Sub

    Private Sub AddAll(log As ActivityLog)
        Dim many = Enumerable.Range(1, 25).Select(Function(i) If(i = 1, "secret-report.docx", "photo-of-anna.jpg")).ToList()
        log.Add(New ActivityEvent() With {.Name = "action", .ActionId = "files.copy", .Folder = "C:\Private\Taxes", .Names = many})
        log.Add(New ActivityEvent() With {.Name = "action", .ActionId = "user.MyTool"})
        log.Add(New ActivityEvent() With {.Name = "launch", .Operation = "CommandLine", .Command = "start example.invalid/inbox"})
        log.Add(New ActivityEvent() With {.Name = "launch", .Operation = "CommandLine", .Command = "7z a -phunter2 x.7z"})
        log.Add(New ActivityEvent() With {.Name = "launch", .Operation = "CommandLine", .Command = """C:\Program Files\7-Zip\7z.exe"" a -phunter2 x.7z"})
        log.Add(New ActivityEvent() With {.Name = "launch", .Operation = "CommandLine", .Command = "curl ftp://anna:hunter2@example.invalid/x"})
        log.Add(New ActivityEvent() With {.Name = "launch", .Operation = "UserCommand", .Command = "p:hunter2", .Program = "filedo"})
        log.Add(New ActivityEvent() With {.Name = "run-end", .Operation = "copy", .Items = 25, .Result = "done", .Seconds = 1.5,
                                          .ErrorText = "--password=hunter2 refused",
                                          .Folder = "filedo x p:hunter2", .Names = {"filedo y p:hunter2"}})
    End Sub
End Module
