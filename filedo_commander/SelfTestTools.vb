Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' FileDO's tools on the selection in filedo_commander.exe --selftest (FILEDO-0420). Every row works in the
' scratch folder: the builders make the expected FileDO commands, the keys sit where the key map names
' them, duplicates and verified move go to the recording job sink and settle with a result, wipe refuses
' without the typed word and on the system drive, the drive tools refuse the system drive and fixed drives
' (test and clean are only built, never run), every tool is in the command list for a fitting selection,
' and the scratch folder can be renamed and deleted after the steps (no handle kept).
Friend Module SelfTestTools

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Joined(list As List(Of String)) As String
        Return If(list Is Nothing, "<nothing>", String.Join("|", list))
    End Function

    Friend Sub Run(root As String)
        Dim folder = Path.Combine(root, "tools")
        Dim data = Path.Combine(folder, "data")
        Directory.CreateDirectory(Path.Combine(data, "sub"))
        Dim a = Path.Combine(data, "a.txt")
        Dim b = Path.Combine(data, "b.txt")
        File.WriteAllText(a, "a")
        File.WriteAllText(b, "b")
        Dim list = Path.Combine(folder, "items.txt")

        Check("tools:hash", Joined(ToolCommands.Hash(New List(Of String) From {a}, Nothing)) = "hash|" & a AndAlso
              Joined(ToolCommands.Hash(New List(Of String) From {a, b}, list)) = "hash|--items-from|" & list)
        Check("tools:duplicates", Joined(ToolCommands.Duplicates(data)) = data & "|cd")
        Check("tools:fdsec", Joined(ToolCommands.Secure(New List(Of String) From {a}, Nothing)) = a & "|secure" AndAlso
              Joined(ToolCommands.Secure(New List(Of String) From {a, b}, list)) = "secure|--items-from|" & list AndAlso
              Joined(ToolCommands.Unsecure("x.fd-sec")) = "x.fd-sec|unsecure|here" AndAlso
              Joined(ToolCommands.Reveal("x.fd-sec")) = "x.fd-sec|reveal" AndAlso
              Not Joined(ToolCommands.Secure(New List(Of String) From {a}, Nothing)).Contains("pe:"))
        ' FILEDO-0382 section 3 item 7: a protect job is the owner's in history, and its password is on no command line.
        Dim protect = SecretPlace.StartInfo("filedo.exe", "pw-7Q", {a, "secure"})
        Check("tools:owner-mark", protect.Environment("FILEDO_ORIGIN") = "owner" AndAlso Not protect.ArgumentList.Contains("pw-7Q"))
        Check("tools:backup-offload", Joined(ToolCommands.Backup(data, folder)) = "backup|" & data & "|to|" & folder & "|y|--verified" AndAlso
              Joined(ToolCommands.Offload(a, folder)) = "offload|" & a & "|to|" & folder & "|--yes")
        Dim wipeOne = ToolCommands.Wipe(New List(Of String) From {a}, "WIPE", Nothing)
        Dim sysRoot = ToolCommands.SystemRoot()
        Check("tools:wipe-typed-word", Joined(wipeOne) = a & "|wipe|--yes" AndAlso
              ToolCommands.Wipe(New List(Of String) From {a}, Nothing, Nothing) Is Nothing AndAlso
              ToolCommands.Wipe(New List(Of String) From {a}, "wipe", Nothing) Is Nothing AndAlso
              ToolCommands.Wipe(New List(Of String) From {a}, "", Nothing) Is Nothing, Joined(wipeOne))
        Check("tools:wipe-system-drive", ToolCommands.Wipe(New List(Of String) From {sysRoot}, "WIPE", Nothing) Is Nothing AndAlso
              ToolCommands.Wipe(New List(Of String) From {Environment.GetFolderPath(Environment.SpecialFolder.Windows)}, "WIPE", Nothing) Is Nothing AndAlso
              Not ToolCommands.IsSystemPlace(a))
        Check("tools:drive-refusals", ToolCommands.DriveRefusal(sysRoot, DriveType.Removable) = "tool.systemRefused" AndAlso
              ToolCommands.DriveRefusal("Q:\", DriveType.Fixed) = "tool.notRemovable" AndAlso
              ToolCommands.DriveRefusal("Q:\", DriveType.Removable) Is Nothing AndAlso
              Joined(ToolCommands.DriveTest("Q:\")) = "Q:\|test" AndAlso Joined(ToolCommands.DriveClean("Q:\")) = "Q:\|clean|--yes")

        Dim registry = ActionRegistry.Create()
        Check("tools:split-commands",
              Joined(SplitCommands.Split("Q:\a.bin", "Q:\out", "fat32", True)) = "split|Q:\a.bin|Q:\out|--size|fat32" AndAlso
              Joined(SplitCommands.Split("Q:\a.bin", "Q:\out", "100MB", False)).EndsWith("|--no-checksum", StringComparison.Ordinal) AndAlso
              Joined(SplitCommands.Combine("Q:\a.bin.001", "Q:\out")) = "combine|Q:\a.bin.001|Q:\out" AndAlso
              SplitCommands.CustomSize("700 mb") = "700MB" AndAlso SplitCommands.CustomSize("0MB") Is Nothing AndAlso
              SplitCommands.CustomSize("big") Is Nothing)
        Dim id = Function(map As KeyMap, key As String) map.Resolve(KeyChord.Parse(key))?.Id
        Dim keysOk = True
        For Each scheme In {KeyScheme.TotalCommander, KeyScheme.NortonDos}
            Dim map As New KeyMap(registry, scheme)
            keysOk = keysOk AndAlso id(map, "Alt+Shift+Enter") = "tool.sizes" AndAlso id(map, "Alt+Shift+F6") = "files.offload"
        Next
        Check("tools:keys", keysOk)

        Dim store As New SettingsStore(Path.Combine(folder, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        Dim sink As New RecordingSink() With {.Folder = folder}
        w.JobSink = sink
        w.Runs = New RunStore(Path.Combine(folder, "store"))
        Try
            Dim ids = {"tool.sizes", "tool.hash", "tool.hashCreate", "tool.split", "tool.duplicates", "tool.secure", "tool.unsecure", "tool.reveal", "tool.wipe",
                       "tool.backup", "files.offload", "drive.test", "drive.clean"}
            Dim item = Function(name As String, isFolder As Boolean) New PanelItem(name, 0, DateTime.Now, isFolder)
            Dim onFile = ActionContext.ForSelection(data, {item("a.txt", False)}, item("a.txt", False))
            Dim onFolder = ActionContext.ForSelection(data, {item("sub", True)}, item("sub", True))
            Dim onSec = ActionContext.ForSelection(data, {item("x.fd-sec", False)}, item("x.fd-sec", False))
            Dim listed = w.Actions.Fitting(onFile).Concat(w.Actions.Fitting(onFolder)).Concat(w.Actions.Fitting(onSec)).Select(Function(x) x.Id).ToList()
            Dim missing = ids.Where(Function(x) Not listed.Contains(x)).ToList()
            Check("tools:command-list", missing.Count = 0 AndAlso Not w.Actions.Fitting(onFile).Any(Function(x) x.Id = "tool.unsecure"),
                  String.Join(",", missing))
            Check("tools:names", ids.All(Function(x) Not String.IsNullOrEmpty(w.Actions.Find(x).Name("en")) AndAlso
                                                    w.Actions.Find(x).Name("en") <> x AndAlso w.Actions.Find(x).Name("uk") <> w.Actions.Find(x).Name("en")))

            Dim answer As JobAnswer = Nothing
            Dim dup = w.SubmitTool(ToolCommands.Duplicates(data), data, answer)
            Dim off = w.SubmitTool(ToolCommands.Offload(a, Path.Combine(folder, "dst")), data, answer)
            Dim jobsOk = dup IsNot Nothing AndAlso off IsNot Nothing AndAlso sink.Requests.Count = 2 AndAlso
                         sink.Requests(0).Place = JobPlace.Background AndAlso Joined(sink.Requests(0).Handed) = data & "|cd" AndAlso
                         sink.Requests(1).Handed(0) = "offload"
            If jobsOk Then
                CommanderWindow.SettleJob(dup, "Passed", 7)
                CommanderWindow.SettleJob(off, "Failed", 8)
                jobsOk = dup.State = "done" AndAlso dup.ExitCode.GetValueOrDefault(-1) = 0 AndAlso off.State = "failed" AndAlso off.ExitCode.GetValueOrDefault(-1) = 1
            End If
            Check("tools:jobs-with-result", jobsOk, sink.Requests.Count.ToString(Globalization.CultureInfo.InvariantCulture))
        Finally
            w.Close()
        End Try

        ' No handle kept: the data folder can be renamed and deleted.
        Dim moved = Path.Combine(folder, "data-renamed")
        Dim freed = False
        Try
            Directory.Move(data, moved)
            Directory.Delete(moved, True)
            freed = Not Directory.Exists(moved)
        Catch ex As Exception
            Check("tools:no-handle", False, ex.Message)
            Return
        End Try
        Check("tools:no-handle", freed)
    End Sub
End Module
