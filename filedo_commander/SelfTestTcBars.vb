Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' The self-test rows of FILEDO-0436 (run from SelfTest.Run): a synthetic Total Commander folder (made-up
' names only) with a top bar, five category bars switched by Alt+1..Alt+5 user commands, a sub-bar, an
' alternative-programs bar on Alt+6, a vertical bar and user commands with placeholders. Every bar kind
' parses, the user commands keep Total Commander's placeholders (phase P06's form), the swaps and the
' missing programs are listed, an unreadable file is refused with a plain message, the Total Commander
' files are left untouched, and Undo after "Take in" puts the bars back.
Friend Module SelfTestTcBars

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Bar(ParamArray buttons As String()()) As String
        Dim sb As New StringBuilder("[Buttonbar]" & vbCrLf & "Buttoncount=" & buttons.Length & vbCrLf)
        For i = 0 To buttons.Length - 1
            Dim n = (i + 1).ToString(Globalization.CultureInfo.InvariantCulture)
            Dim b = buttons(i)
            sb.Append("button" & n & "=" & b(0) & vbCrLf & "cmd" & n & "=" & b(1) & vbCrLf)
            If b.Length > 2 Then sb.Append("menu" & n & "=" & b(2) & vbCrLf)
            If b.Length > 3 Then sb.Append("param" & n & "=" & b(3) & vbCrLf)
        Next
        Return sb.ToString()
    End Function

    Public Sub Run(scratch As String)
        Dim tc = Path.Combine(scratch, "tc-bars-fixture")
        Dim bars = Path.Combine(tc, "Bars")
        Directory.CreateDirectory(bars)
        Dim tools = Path.Combine(scratch, "tc-bars-tools")
        Directory.CreateDirectory(Path.Combine(tools, "old"))
        Directory.CreateDirectory(Path.Combine(tools, "new"))
        For Each f In {"old\SampleOwn.exe", "new\SampleOwn.exe", "TeraCopy.exe", "Kremlin.exe", "Viewer.exe"}
            File.WriteAllText(Path.Combine(tools, f), "")
        Next
        Dim t = tools & "\"

        Dim unicode As New UnicodeEncoding(False, True)
        File.WriteAllText(Path.Combine(tc, "wincmd.ini"), String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0",
            "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\Bars\top.bar",
            "[ButtonbarVertical]", "Buttonbar=%COMMANDER_PATH%\Bars\vertical.bar",
            "[Shortcuts]", "A+1=em_bar1", "A+2=em_bar2", "A+3=em_bar3", "A+4=em_bar4", "A+5=em_bar5", "A+6=em_alt"), unicode)
        Dim cmds As New StringBuilder()
        For i = 1 To 5
            cmds.Append("[em_bar" & i & "]" & vbCrLf & "cmd=openbar %COMMANDER_PATH%\Bars\cat" & i & ".bar" & vbCrLf)
        Next
        cmds.Append("[em_alt]" & vbCrLf & "cmd=OPENBAR ""%COMMANDER_PATH%\Bars\alt.bar""" & vbCrLf)
        cmds.Append("[em_bak]" & vbCrLf & "cmd=" & t & "Viewer.exe" & vbCrLf & "param=%P%N %T" & vbCrLf & "menu=Make a copy" & vbCrLf)
        cmds.Append("[em_hid]" & vbCrLf & "cmd=cm_SwitchHidSys" & vbCrLf)
        cmds.Append("[em_exit_param]" & vbCrLf & "cmd=cm_Exit" & vbCrLf & "param=1" & vbCrLf)
        cmds.Append("[em_exit_plain]" & vbCrLf & "cmd=cm_Exit" & vbCrLf)
        File.WriteAllText(Path.Combine(tc, "usercmd.ini"), cmds.ToString(), Encoding.UTF8)

        File.WriteAllText(Path.Combine(bars, "top.bar"), Bar(
            {t & "Viewer.exe,0", "cm_SwitchHidSys", "Hidden"},
            {"", ""},
            {t & "old\SampleOwn.exe", t & "old\SampleOwn.exe", "SampleOwn.exe"},
            {"", "em_bak", "Make a copy"},
            {"", "cm_NoSuchThing", "Gone"},
            {t & "Viewer.exe", "%COMMANDER_PATH%\Bars\topic.bar", "Topic"}), unicode)
        File.WriteAllText(Path.Combine(bars, "topic.bar"), Bar({t & "Viewer.exe", t & "Viewer.exe", "Viewer.exe", "%N"}, {"", "openbar %COMMANDER_PATH%\Bars\top.bar", "Back"}), Encoding.ASCII)
        File.WriteAllText(Path.Combine(bars, "cat1.bar"), Bar({"", t & "TeraCopy.exe", "TeraCopy.exe", "%S"}, {"", t & "Kremlin.exe", "Kremlin"}), Encoding.ASCII)
        Dim oldEnv = Environment.GetEnvironmentVariable("FILEDO_TEST_TC_DIR")
        Environment.SetEnvironmentVariable("FILEDO_TEST_TC_DIR", tools)
        Dim before As Dictionary(Of String, Byte()) = Nothing
        Dim inUse As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {{"SampleOwn.exe", t & "new\SampleOwn.exe"}}
        Dim problem As String = Nothing
        Dim s As TcBarSet = Nothing
        Try
            File.WriteAllText(Path.Combine(bars, "cat2.bar"), Bar({"", "C:\Nowhere\Missing.exe", "Missing.exe"}, {"", "%FILEDO_TEST_TC_DIR%\Viewer.exe", "EnvApp"}, {"", "%NO_SUCH_VAR_XYZ%\App.exe", "UnresolvedVar"}), Encoding.ASCII)
            File.WriteAllText(Path.Combine(bars, "cat3.bar"), Bar({"", "cd C:\Alpha", "Alpha"}, {"", """" & t & "Viewer.exe"" /x", "Quoted", "%N"}), Encoding.ASCII)
            File.WriteAllText(Path.Combine(bars, "cat4.bar"), Bar({"", "em_hid", "Hidden"}), Encoding.ASCII)
            File.WriteAllText(Path.Combine(bars, "cat5.bar"), Bar({"", "*" & t & "Viewer.exe", "Admin"}), Encoding.ASCII)
            File.WriteAllText(Path.Combine(bars, "alt.bar"), Bar({"", t & "Viewer.exe", "Alt viewer"}), Encoding.ASCII)
            File.WriteAllText(Path.Combine(bars, "vertical.bar"), Bar({"", "cm_Copy", "Copy"}, {"", ""},
                {"", "cm_MkDir", "New folder"}, {"", "cm_ShowOnlySelected", "Selected"},
                {"", "cm_SrcCustomView1", "Custom view"}, {"", "cm_FileSync", "Synchronize"},
                {"", "cm_Exit", "Exit"}, {"", "cm_Exit 1", "Parameterized exit"},
                {"", "cm_Exit", "Exit with param", "1"}, {"", "em_exit_param", "User exit with param"},
                {"", "em_exit_plain", "User exit with button param", "9"},
                {"", "cm_NoSuchThing", "Unknown"}), Encoding.ASCII)
            before = Directory.GetFiles(tc, "*", SearchOption.AllDirectories).ToDictionary(Function(f) f, Function(f) File.ReadAllBytes(f))

            s = TcBarReader.Read(Path.Combine(tc, "wincmd.ini"), problem, inUse, Function(p) File.Exists(p))
        Finally
            Environment.SetEnvironmentVariable("FILEDO_TEST_TC_DIR", oldEnv)
        End Try
        Check("tcbars:read", s IsNot Nothing, problem)
        If s Is Nothing Then Return

        Dim registry = ActionRegistry.Create()
        Dim keyRows = TcKeys.Sort(New List(Of KeyValuePair(Of String, String)) From {
            New KeyValuePair(Of String, String)("C+1", "cm_ShowOnlySelected"),
            New KeyValuePair(Of String, String)("C+2", "cm_SrcCustomView1"),
            New KeyValuePair(Of String, String)("C+3", "cm_FileSync"),
            New KeyValuePair(Of String, String)("C+4", "cm_Exit"),
            New KeyValuePair(Of String, String)("C+5", "cm_Exit 1"),
            New KeyValuePair(Of String, String)("A+F4", "cm_Exit"),
            New KeyValuePair(Of String, String)("C+6", "cm_NoSuchThing"),
            New KeyValuePair(Of String, String)("C+7", "cm_Exit>1")}, False, registry)
        Check("tcbars:tc-key-actions", keyRows(0).ActionId = "view.selectedOnly" AndAlso
              keyRows(0).Verdict = TcKeyVerdict.Taken AndAlso keyRows(0).Milestone = 1 AndAlso
              keyRows(1).ActionId = "view.columns" AndAlso
              keyRows(1).Verdict = TcKeyVerdict.Taken AndAlso keyRows(1).Milestone = 1 AndAlso
              keyRows(2).ActionId = "sync.folders" AndAlso
              keyRows(2).Verdict = TcKeyVerdict.Taken AndAlso keyRows(2).Milestone = 1 AndAlso
              keyRows(3).ActionId = "app.quit" AndAlso keyRows(3).Verdict = TcKeyVerdict.Taken AndAlso
              keyRows(3).Milestone = 1 AndAlso
              keyRows(4).ActionId Is Nothing AndAlso
              keyRows(4).Verdict = TcKeyVerdict.Dropped AndAlso keyRows(4).Reason = "Commander has no such command" AndAlso
              keyRows(5).ActionId Is Nothing AndAlso
              keyRows(5).Verdict = TcKeyVerdict.Dropped AndAlso keyRows(5).Reason = "the key belongs to Windows or to every scheme" AndAlso
              ChordRules.Refusal(KeyChord.Parse("Alt+F4")) = "refuse.windows" AndAlso
              keyRows(6).ActionId Is Nothing AndAlso
              keyRows(6).Verdict = TcKeyVerdict.Dropped AndAlso keyRows(6).Reason = "Commander has no such command" AndAlso
              keyRows(7).ActionId Is Nothing AndAlso
              keyRows(7).Verdict = TcKeyVerdict.Dropped AndAlso keyRows(7).Reason = "Commander has no such command" AndAlso
              TcKeys.ActionOf("cm_ShowOnlySelected") = "view.selectedOnly" AndAlso
              TcKeys.ActionOf("cm_SrcCustomView1") = "view.columns" AndAlso
              TcKeys.ActionOf("cm_FileSync") = "sync.folders" AndAlso
              TcKeys.ActionOf("cm_Exit") = "app.quit" AndAlso
              TcKeys.ActionOf("cm_Exit", "   ") = "app.quit" AndAlso
              TcKeys.ActionOf("cm_Exit 1") Is Nothing AndAlso
              TcKeys.ActionOf("cm_Exit", "1") Is Nothing AndAlso
              TcKeys.ActionOf("cm_Exit", "0") Is Nothing AndAlso
              TcKeys.ActionOf("cm_Exit>1") Is Nothing AndAlso
              TcKeys.ActionOf("cm_NoSuchThing") Is Nothing)

        Dim top = s.BarAt(BarPlace.Top)
        Check("tcbars:top-bar", top IsNot Nothing AndAlso top.Items.Count = 5 AndAlso top.Items(1).Type = BarItemType.Separator AndAlso
              top.Items(0).Icon.EndsWith("Viewer.exe,0", StringComparison.OrdinalIgnoreCase),
              If(top Is Nothing, "none", top.Items.Count.ToString() & " icon=" & top.Items(0).Icon))
        Check("tcbars:category-bars", Enumerable.Range(1, 5).All(Function(i) s.BarAt(BarPlace.Category, i) IsNot Nothing))
        Dim vertical = s.BarAt(BarPlace.Center)
        Check("tcbars:vertical-bar", vertical IsNot Nothing AndAlso vertical.Items.Count = 7 AndAlso
              vertical.Items(0).Run.Kind = ButtonKind.Action AndAlso vertical.Items(0).Run.Target = "files.copy")
        Check("tcbars:tc-button-actions", vertical.Items(3).Run.Kind = ButtonKind.Action AndAlso
              vertical.Items(3).Run.Target = "view.selectedOnly" AndAlso
              vertical.Items(4).Run.Kind = ButtonKind.Action AndAlso
              vertical.Items(4).Run.Target = "view.columns" AndAlso
              vertical.Items(5).Run.Kind = ButtonKind.Action AndAlso vertical.Items(5).Run.Target = "sync.folders" AndAlso
              vertical.Items(6).Run.Kind = ButtonKind.Action AndAlso vertical.Items(6).Run.Target = "app.quit" AndAlso
              registry.Find("sync.folders") IsNot Nothing AndAlso
              Not registry.Find("sync.folders").IsHeld AndAlso
              registry.Find("app.quit") IsNot Nothing AndAlso
              Not registry.Find("app.quit").IsHeld AndAlso
              registry.Find("app.quit").Milestone = 1 AndAlso
              s.Dropped.Contains("Parameterized exit - Commander has no such command") AndAlso
              s.Dropped.Contains("Exit with param - Commander has no such command") AndAlso
              s.Dropped.Contains("User exit with param - Commander has no such command") AndAlso
              s.Dropped.Contains("User exit with button param - Commander has no such command") AndAlso
              s.Dropped.Contains("Unknown - Commander has no such command") AndAlso
              registry.Find("view.columns") IsNot Nothing AndAlso
              Not registry.Find("view.columns").IsHeld AndAlso
              registry.Find("view.columns").Milestone = 1)
        Dim topic = top.Items.LastOrDefault()
        Check("tcbars:sub-bar", topic IsNot Nothing AndAlso topic.Type = BarItemType.SubBar AndAlso topic.Items.Count = 1)
        Dim cat5 = s.BarAt(BarPlace.Category, 5)
        Check("tcbars:back-link-not-copied", s.Links = 1, s.Links.ToString())
        Check("tcbars:alternative-as-sub-bar", cat5.Items.Last().Type = BarItemType.SubBar AndAlso cat5.Items.Last().Caption = "alt")
        Check("tcbars:admin-button", cat5.Items(0).Run.RunAsAdmin)
        Dim quoted = s.BarAt(BarPlace.Category, 3).Items(1).Run
        Check("tcbars:command-with-arguments", quoted.Target = t & "Viewer.exe" AndAlso quoted.Parameters = "/x %N", quoted.Parameters)
        Check("tcbars:folder-button", s.BarAt(BarPlace.Category, 3).Items(0).Run.Kind = ButtonKind.Folder)
        Check("tcbars:user-command-internal-as-action", s.BarAt(BarPlace.Category, 4).Items(0).Run.Target = "view.hidden")

        Dim bak = s.UserCommands.FirstOrDefault(Function(c) c.Id = "em_bak")
        Check("tcbars:user-commands", s.UserCommands.Count = 1 AndAlso bak IsNot Nothing AndAlso bak.Parameters = "%P%N %T" AndAlso bak.Name = "Make a copy",
              s.UserCommands.Count.ToString())
        Check("tcbars:user-command-button", top.Items(3).Run.Kind = ButtonKind.UserCommand AndAlso top.Items(3).Run.Target = "em_bak")
        Check("tcbars:dropped", s.Dropped.Count = 6 AndAlso s.Dropped.Any(Function(d) d.Contains("no such command")) AndAlso
              s.Dropped.Any(Function(d) d.Contains("Unknown")), s.Dropped.Count.ToString())
        Check("tcbars:swaps-filedo", s.Swaps.Any(Function(w) w.ToTarget = "copy") AndAlso s.Swaps.Any(Function(w) w.ToTarget = "secure"))
        Check("tcbars:swap-stale-copy", s.Swaps.Any(Function(w) w.Kind = TcSwapKind.StaleCopy AndAlso w.ToTarget.EndsWith("new\SampleOwn.exe")))
        Check("tcbars:missing", s.Missing.Count = 1 AndAlso s.Missing(0).EndsWith("Missing.exe"))
        Check("tcbars:app-quoted", s.Applications.Any(Function(a) a.SourceLabel = "Quoted" AndAlso a.Status = TcAppStatus.Available AndAlso a.Parameters = "/x %N"))
        Check("tcbars:app-environment", s.Applications.Any(Function(a) a.SourceLabel = "EnvApp" AndAlso a.Status = TcAppStatus.Available AndAlso a.Program = t & "Viewer.exe"))
        Check("tcbars:app-missing", s.Applications.Any(Function(a) a.SourceLabel = "Missing.exe" AndAlso a.Status = TcAppStatus.Missing AndAlso a.Reason.Length > 0))
        Check("tcbars:app-unresolved", s.Applications.Any(Function(a) a.SourceLabel = "UnresolvedVar" AndAlso a.Status = TcAppStatus.Unresolved AndAlso a.Reason.Length > 0))
        Check("tcbars:app-elevation", s.Applications.Any(Function(a) a.SourceLabel = "Admin" AndAlso a.Status = TcAppStatus.ElevationRequired AndAlso a.RunAsAdmin))
        Dim previewText = String.Join(vbLf, s.PreviewLines())
        Check("tcbars:app-preview", previewText.Contains("Quoted") AndAlso previewText.Contains("Missing.exe") AndAlso previewText.Contains("UnresolvedVar") AndAlso previewText.Contains("Admin"))
        ' Own buttons (tooltip = the bare program name, with or without its extension): SampleOwn, the topic viewer, TeraCopy, Kremlin, Missing.
        Check("tcbars:own-buttons", s.OwnButtons = 5, s.OwnButtons.ToString())
        Dim counts = s.Counts().ToJsonString()
        Check("tcbars:counts-carry-no-names", Not counts.Contains("Viewer") AndAlso Not counts.Contains("tc-bars"))

        ' Take in, then Undo.
        Dim settings = Path.Combine(scratch, "tc-bars-settings")
        Dim lib0 As New BarLibrary(settings)
        lib0.SeedStarters()
        lib0.Load()
        Dim starters = lib0.ExportPart().ToJsonString()
        Dim takeProblem = TcBarTakeIn.Apply(lib0, s)
        Check("tcbars:take-in", takeProblem Is Nothing AndAlso lib0.BarAt(BarPlace.Top) IsNot Nothing AndAlso
              lib0.BarAt(BarPlace.Category, 1).FileName = "tc-bar-1" AndAlso lib0.FindCommand("em_bak") IsNot Nothing, takeProblem)
        Dim copied = lib0.BarAt(BarPlace.Category, 1).Items(0).Run
        Check("tcbars:swap-applied", copied.Kind = ButtonKind.FileDo AndAlso copied.Target = "copy")
        Check("tcbars:undo", TcBarTakeIn.Undo(lib0) AndAlso lib0.ExportPart().ToJsonString() = starters AndAlso Not TcBarTakeIn.CanUndo(lib0))

        ' UI-08: the three TC take-over callers write and undo separate undo files without overwriting one another.
        Dim threeDir = Path.Combine(scratch, "tc-three-undo")
        Dim lib3 As New BarLibrary(threeDir)
        lib3.SeedStarters()
        lib3.Load()
        Dim advFile = SettingsPageAdvanced.AdvancedBarsUndoFile
        Dim barsFile = SettingsPageBars.BarsUndoFile
        Dim userFile = SettingsPageUserCommands.UserCommandsUndoFile
        Dim distinctNames = (New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {advFile, barsFile, userFile}).Count = 3
        Dim pAdv = TcBarTakeIn.Apply(lib3, s, undoFileName:=advFile)
        Dim pBars = TcBarTakeIn.Apply(lib3, s, takeBars:=Nothing, takeCommands:=False, undoFileName:=barsFile)
        Dim pUser = TcBarTakeIn.Apply(lib3, s, takeBars:=Array.Empty(Of String)(), takeCommands:=True, undoFileName:=userFile)
        Dim allPresent = TcBarTakeIn.CanUndo(lib3, advFile) AndAlso TcBarTakeIn.CanUndo(lib3, barsFile) AndAlso TcBarTakeIn.CanUndo(lib3, userFile)
        Dim undoBarsOnly = TcBarTakeIn.Undo(lib3, barsFile) AndAlso Not TcBarTakeIn.CanUndo(lib3, barsFile) AndAlso
                           TcBarTakeIn.CanUndo(lib3, advFile) AndAlso TcBarTakeIn.CanUndo(lib3, userFile)
        Dim undoRest = TcBarTakeIn.Undo(lib3, userFile) AndAlso TcBarTakeIn.Undo(lib3, advFile) AndAlso
                       Not TcBarTakeIn.CanUndo(lib3, advFile) AndAlso Not TcBarTakeIn.CanUndo(lib3, userFile)
        Check("tc:three-undo-files", distinctNames AndAlso pAdv Is Nothing AndAlso pBars Is Nothing AndAlso pUser Is Nothing AndAlso
              allPresent AndAlso undoBarsOnly AndAlso undoRest,
              $"distinct={distinctNames} present={allPresent} barsOnly={undoBarsOnly} rest={undoRest}")

        Dim after = Directory.GetFiles(tc, "*", SearchOption.AllDirectories)
        Check("tcbars:tc-files-untouched", after.Length = before.Count AndAlso after.All(Function(f) before.ContainsKey(f) AndAlso before(f).SequenceEqual(File.ReadAllBytes(f))))

        ' Refusals.
        Dim junk = Path.Combine(scratch, "tc-bars-junk.ini")
        File.WriteAllBytes(junk, {0, 1, 2, 3, 4})
        Dim bad = TcBarReader.Read(junk, problem)
        Check("tcbars:refuse-foreign", bad Is Nothing AndAlso problem = CommanderText.T("tc.bars.notSettingsFile"), problem)
        Dim gone = TcBarReader.Read(Path.Combine(scratch, "no-such", "wincmd.ini"), problem)
        Check("tcbars:refuse-unreadable", gone Is Nothing AndAlso problem = String.Format(Globalization.CultureInfo.CurrentCulture,
              CommanderText.T("tc.bars.settingsUnreadable"), NameOf(DirectoryNotFoundException)), problem)
        File.WriteAllBytes(Path.Combine(bars, "cat2.bar"), {0, 1, 2})
        Dim partial_ = TcBarReader.Read(Path.Combine(tc, "wincmd.ini"), problem, inUse, Function(p) File.Exists(p))
        Check("tcbars:unreadable-bar-named", partial_ IsNot Nothing AndAlso partial_.NotRead.Any(Function(n) n.StartsWith("cat2.bar", StringComparison.Ordinal)))
        Check("tcbars:notread-localized", partial_ IsNot Nothing AndAlso partial_.NotRead.Any(Function(n) n = String.Format(
              Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.notRead.notBar"), "cat2.bar")))
        Dim mainProblem As String = Nothing
        Dim badMain = TcReader.Read(junk, Nothing, mainProblem)
        Check("tcreader:refuse-foreign", badMain Is Nothing AndAlso mainProblem = CommanderText.T("tc.bars.notSettingsFile"), mainProblem)

        ' Regression: INI outer double-quotes, doubled-quote program with args, empty cmd with icon, and literal password.
        Dim edgeTc = Path.Combine(scratch, "tc-bars-edge")
        Directory.CreateDirectory(edgeTc)
        File.WriteAllText(Path.Combine(edgeTc, "wincmd.ini"), String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0",
            "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\edge.bar"), unicode)
        Const Q As String = """"
        File.WriteAllText(Path.Combine(edgeTc, "edge.bar"), Bar(
            {t & "Viewer.exe", Q & Q & t & "Viewer.exe" & Q & Q, "DoubleQuoted"},
            {t & "Viewer.exe", Q & Q & t & "Viewer.exe" & Q & " " & Q & "sample.txt" & Q & Q, "DoubleQuotedArgs"},
            {t & "Viewer.exe", Q & Q & t & "Viewer.exe" & Q & Q & " /flag", "DoubleQuotedFlag"},
            {t & "Viewer.exe", "", "EmptyWithIcon"},
            {"", "cd ", "EmptyCd"},
            {"", t & "7z.exe", "SecretBtn", "a -pmysecret out.7z file.txt"}), unicode)
        File.WriteAllText(Path.Combine(edgeTc, "usercmd.ini"), String.Join(vbCrLf,
            "[em_dq]", "cmd=" & Q & Q & t & "Viewer.exe" & Q & Q & " /u", "menu=DQ",
            "[em_empty_dq]", "cmd=" & Q & Q & Q & Q,
            "[em_secret_u]", "cmd=" & t & "7z.exe", "param=a -psecret out.7z a.txt"), Encoding.UTF8)
        Dim edgeProblem As String = Nothing
        Dim edgeSet = TcBarReader.Read(Path.Combine(edgeTc, "wincmd.ini"), edgeProblem, Nothing, Function(p) File.Exists(p))
        Dim edgeTop = edgeSet?.BarAt(BarPlace.Top)
        Dim edgeLib As New BarLibrary(Path.Combine(scratch, "tc-bars-edge-settings"))
        Dim edgeApply = If(edgeSet Is Nothing, "not read", TcBarTakeIn.Apply(edgeLib, edgeSet))
        Dim dqOk = edgeTop IsNot Nothing AndAlso edgeTop.Items.Count = 3 AndAlso
                   edgeTop.Items(0).Run.Target = t & "Viewer.exe" AndAlso
                   edgeTop.Items(1).Run.Target = t & "Viewer.exe" AndAlso edgeTop.Items(1).Run.Parameters.Contains("sample.txt") AndAlso
                   edgeTop.Items(2).Run.Target = t & "Viewer.exe" AndAlso edgeTop.Items(2).Run.Parameters = "/flag"
        Dim ucmdOk = edgeSet IsNot Nothing AndAlso edgeSet.UserCommands.Count = 1 AndAlso
                     edgeSet.UserCommands(0).Id = "em_dq" AndAlso
                     edgeSet.UserCommands(0).Program = t & "Viewer.exe" AndAlso
                     edgeSet.UserCommands(0).Parameters = "/u"
        Check("tcbars:double-quotes-empty-and-secret",
              edgeSet IsNot Nothing AndAlso dqOk AndAlso ucmdOk AndAlso edgeApply Is Nothing AndAlso
              edgeSet.Dropped.Any(Function(d) d.Contains("EmptyWithIcon")) AndAlso
              edgeSet.Dropped.Any(Function(d) d.Contains("EmptyCd")) AndAlso
              edgeSet.Dropped.Any(Function(d) d.Contains("SecretBtn")) AndAlso
              edgeSet.Dropped.Any(Function(d) d.Contains("em_secret_u")),
              $"problem={edgeProblem} apply={edgeApply} items={If(edgeTop?.Items.Count, -1)} ucmds={If(edgeSet?.UserCommands.Count, -1)} dropped={If(edgeSet?.Dropped.Count, -1)}")

        ' FILEDO-1623: multi-session bar discovery and selective bars Undo across two synthetic TC sessions.
        Dim ms2 = Path.Combine(scratch, "tc-bars-session2")
        Directory.CreateDirectory(ms2)
        File.WriteAllText(Path.Combine(ms2, "wincmd.ini"), String.Join(vbCrLf,
            "[Configuration]", "DarkMode=0",
            "[Buttonbar]", "Buttonbar=%COMMANDER_PATH%\s2.bar"), unicode)
        File.WriteAllText(Path.Combine(ms2, "s2.bar"), Bar({"", "cm_Copy", "Copy S2"}), Encoding.ASCII)
        Dim ms2Snap = Directory.GetFiles(ms2).ToDictionary(Function(f) f, Function(f) File.ReadAllBytes(f))
        Dim savedOverride = TcFolder.DiscoverCandidatesOverride
        Try
            TcFolder.DiscoverCandidatesOverride = Function() New List(Of KeyValuePair(Of TcSessionSource, String)) From {
                New KeyValuePair(Of TcSessionSource, String)(TcSessionSource.RegistryUser, tc),
                New KeyValuePair(Of TcSessionSource, String)(TcSessionSource.RegistryMachine, ms2)
            }
            Dim sessions = TcFolder.FindAll()
            Dim s2Problem As String = Nothing
            Dim s2Set = If(sessions.Count = 2, TcBarReader.Read(sessions(1).MainFile, s2Problem), Nothing)
            Dim msLib As New BarLibrary(Path.Combine(scratch, "tc-bars-ms-settings"))
            msLib.SeedStarters()
            msLib.Load()
            Dim msBefore = msLib.ExportPart().ToJsonString()
            Dim msApply = If(s2Set Is Nothing, "missing", TcBarTakeIn.Apply(msLib, s2Set, takeCommands:=False, undoFileName:=SettingsPageAdvanced.AdvancedBarsUndoFile))
            Dim msAppliedOk = msApply Is Nothing AndAlso msLib.BarAt(BarPlace.Top) IsNot Nothing AndAlso msLib.BarAt(BarPlace.Top).Items.Count = 1
            Dim msUndoOk = TcBarTakeIn.Undo(msLib, SettingsPageAdvanced.AdvancedBarsUndoFile) AndAlso msLib.ExportPart().ToJsonString() = msBefore
            Dim msUntouched = ms2Snap.All(Function(kv) File.ReadAllBytes(kv.Key).SequenceEqual(kv.Value))
            Check("tcbars:multi-session-apply-undo", sessions.Count = 2 AndAlso s2Set IsNot Nothing AndAlso msAppliedOk AndAlso msUndoOk AndAlso msUntouched,
                  $"sessions={sessions.Count}; apply={msApply}; applied={msAppliedOk}; undo={msUndoOk}; untouched={msUntouched}")
        Finally
            TcFolder.DiscoverCandidatesOverride = savedOverride
        End Try
    End Sub
End Module
