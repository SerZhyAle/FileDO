Option Strict On
Option Explicit On
Option Infer On

Imports FileDOCommander.FileDOCommander
Imports System.IO

' FILEDO-0701: the multi-rename plan - masks, facts, presets, preflight, ordering and the one chain.
Friend Module SelfTestMultiRename

    Friend Sub Run(scratch As String)
        Dim dir = Path.Combine(scratch, "multi-rename")
        Directory.CreateDirectory(dir)
        Dim make = Function(name As String)
                       Dim p = Path.Combine(dir, name)
                       File.WriteAllText(p, name)
                       File.SetLastWriteTime(p, New DateTime(2024, 3, 5, 7, 8, 9))
                       Return p
                   End Function
        Dim a = make("a.TXT")
        Dim b = make("b.txt")
        make("taken.txt")
        Dim items = MultiRename.ReadItems({a, b})
        Dim names = Function(o As RenameOptions) String.Join("|", MultiRename.Preview(items, o).Select(Function(r) r.NewName))
        Dim states = Function(o As RenameOptions) String.Join("|", MultiRename.Preview(items, o).Select(Function(r) r.Status))

        Dim got = names(New RenameOptions() With {.NameMask = "[N]_[C]_[Y][M][D]-[h][m][s]", .CounterStart = 5, .CounterStep = 5, .CounterWidth = 3})
        SelfTest.Check("mren:masks-counter-date", got = "a_005_20240305-070809.TXT|b_010_20240305-070809.txt", got)
        got = names(New RenameOptions() With {.NameMask = "x [N]", .Find = "x ", .Replace = "y", .CaseMode = RenameCase.Lower})
        SelfTest.Check("mren:replace-and-case", got = "ya.txt|yb.txt", got)
        got = names(New RenameOptions() With {.NameMask = "zz [N]", .Find = "^(\w+) (\w+)$", .Replace = "$2 $1", .UseRegex = True, .CaseMode = RenameCase.Words})
        SelfTest.Check("mren:regex-and-words", got = "A Zz.txt|B Zz.txt", got)

        items(0).Facts = New FactResult(a, FactOutcome.Supported, New DateTime(2020, 1, 2), New MusicTags() With {.Artist = "AC/DC", .Title = "T"})
        items(0).ProductName = "Prod"
        items(0).ProductVersion = "1.2"
        Dim first = Function(id As String) MultiRename.Preview(items, MultiRename.Preset(id))(0).NewName
        got = String.Join("|", MultiRename.PresetIds.Select(first))
        SelfTest.Check("mren:six-presets", got = "AC-DC - T.TXT|a 2020-01-02.TXT|a.TXT|a.txt|multi-rename 01.TXT|Prod 1.2.TXT", got)
        got = states(MultiRename.Preset("music"))
        SelfTest.Check("mren:missing-fact-blocks", got = "ok|missing" AndAlso Not MultiRename.CanStart(MultiRename.Preview(items, MultiRename.Preset("music"))), got)

        SelfTest.Check("mren:invalid-names", Not {"", "a:b", "x.", "x ", "con.txt", "LPT1", "a\b"}.Any(Function(n) MultiRename.ValidName(n)) AndAlso
                       MultiRename.ValidName("com10.txt"))
        got = states(New RenameOptions() With {.NameMask = "[Q]"})
        SelfTest.Check("mren:unknown-token", got = "invalid|invalid", got)
        got = states(New RenameOptions() With {.NameMask = "same"})
        SelfTest.Check("mren:batch-clash", got = "clash|clash", got)
        got = states(New RenameOptions() With {.NameMask = "taken", .ExtMask = "txt", .CounterStart = 1})
        SelfTest.Check("mren:disk-clash", got = "clash|clash", got)

        Dim row = Function(oldName As String, newName As String) New RenameRow() With {.Status = "ok",
                      .Item = New RenameItem() With {.FullPath = Path.Combine(dir, oldName)}, .NewPath = Path.Combine(dir, newName)}
        Dim order = Function(rows As RenameRow()) String.Join(" ", MultiRename.Moves(rows.ToList(), Function() "t").
                        Select(Function(m) Path.GetFileName(m.Item1) & ">" & Path.GetFileName(m.Item2)))
        got = order({row("1", "2"), row("2", "3")})
        SelfTest.Check("mren:dependency-order", got = "2>3 1>2", got)
        got = order({row("1", "2"), row("2", "3"), row("3", "1")})
        SelfTest.Check("mren:cycle", got = "1>rename-t.tmp 3>1 2>3 rename-t.tmp>2", got)
        got = order({row("n", "N")})
        SelfTest.Check("mren:case-only", got = "n>N", got)

        Dim preview = MultiRename.Preview(items, New RenameOptions() With {.NameMask = "[N]-new"})
        Dim plan = MultiRename.Plan(preview, dir)
        SelfTest.Check("mren:one-atomic-chain", plan.Kind = RunKind.Rename AndAlso plan.Steps.Count = 2 AndAlso plan.Atomic AndAlso
                       plan.StopOnError AndAlso plan.Arguments("c", "e", "s").Contains("--atomic"))
        File.AppendAllText(b, "changed")
        SelfTest.Check("mren:stale-input", Not MultiRename.Recheck(preview) AndAlso preview(1).Status = "stale", preview(1).Status)

        Dim inner = Path.Combine(dir, "sub")
        Directory.CreateDirectory(inner)
        File.WriteAllText(Path.Combine(inner, "f"), "f")
        Dim nested = MultiRename.Preview(MultiRename.ReadItems({inner, Path.Combine(inner, "f")}), New RenameOptions() With {.NameMask = "[N]2"})
        SelfTest.Check("mren:nested-refused", nested(1).Status = "nested" AndAlso Not MultiRename.CanStart(nested), nested(1).Status)

        Dim gone = MultiRename.Preview(MultiRename.ReadItems({Path.Combine(dir, "gone.txt")}), New RenameOptions() With {.NameMask = "n"})
        SelfTest.Check("mren:inaccessible-input", gone(0).Status = "stale" AndAlso Not MultiRename.CanStart(gone), gone(0).Status)

        Dim w As New CommanderWindow(New SettingsStore(Path.Combine(dir, "settings"), "SELFTEST-PC"))
        w.CloseAnswerForTest = Function() "keep"
        Try
            Dim submitted As RunPlan = Nothing
            w.MultiRenamePromptForTest = Function(rows) True
            w.MultiRenameOptionsForTest = New RenameOptions() With {.NameMask = "[N]-2"}
            w.RenameBatchSubmitForTest = Sub(made) submitted = made
            w.RunAction(w.Actions.Find("files.multiRename"),
                        ActionContext.ForSelection(dir, {New PanelItem("a.TXT", 1, DateTime.Now, False) With {.Marked = True}}, Nothing))
            SelfTest.Check("mren:action-submits-one-job", submitted IsNot Nothing AndAlso submitted.Steps.Count = 1 AndAlso
                           submitted.Steps(0)(2).EndsWith("a-2.TXT", StringComparison.Ordinal) AndAlso submitted.Atomic)
        Finally
            w.Close()
        End Try
    End Sub

End Module
