Option Strict On
Option Explicit On
Option Infer On

Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe

' Deleting where there is no Recycle Bin (FILEDO-0371): the decision, what the job pages then start and
' the question they ask, on made-up drives. Nothing is deleted and no file of the person is read.
Friend Module SelfTestRecycleBin

    Friend Sub RunChecks(check As Action(Of String, Boolean, String), host As FileDoKitHost,
                         makeJob As Func(Of String, WpfJobPageView))
        CheckDecision(check)

        Dim bin As New BinVolume With {.Root = "K:\", .IsFixed = True, .BinAnswers = True, .LimitBytes = 1000000}
        Dim card As New BinVolume With {.Root = "M:\"}
        Dim share As New BinVolume With {.Root = "\\nas\photos\", .IsNetwork = True}
        Dim saved = RecycleBin.VolumeForTest
        RecycleBin.VolumeForTest = Function(p)
                                       If p.StartsWith("K:", StringComparison.OrdinalIgnoreCase) Then Return bin
                                       If p.StartsWith("M:", StringComparison.OrdinalIgnoreCase) Then Return card
                                       If p.StartsWith("\\nas\", StringComparison.OrdinalIgnoreCase) Then Return share
                                       Return Nothing
                                   End Function
        Try
            CheckCompare(check, makeJob)
            CheckDuplicates(check, makeJob)
            CheckSealed(check, makeJob)
        Finally
            RecycleBin.VolumeForTest = saved
        End Try
        CheckWords(check, host)
    End Sub

    Private Sub CheckDecision(check As Action(Of String, Boolean, String))
        Dim bin = Function() New BinVolume With {.Root = "K:\", .IsFixed = True, .BinAnswers = True, .LimitBytes = 100}
        Dim off = bin() : off.TurnedOff = True
        Dim none = bin() : none.LimitBytes = 0
        Dim silent = bin() : silent.BinAnswers = False
        Dim got = New BinAnswer() {
            RecycleBin.Answer(bin(), 100), RecycleBin.Answer(Nothing, 100),
            RecycleBin.Answer(New BinVolume With {.Root = "M:\"}, 1),
            RecycleBin.Answer(New BinVolume With {.IsNetwork = True}, 1),
            RecycleBin.Answer(off, 1), RecycleBin.Answer(none, 1), RecycleBin.Answer(silent, 1),
            RecycleBin.Answer(bin(), 101)}
        Dim wanted = New BinAnswer() {
            BinAnswer.Kept, BinAnswer.Kept, BinAnswer.NotFixed, BinAnswer.Network,
            BinAnswer.TurnedOff, BinAnswer.TurnedOff, BinAnswer.TurnedOff, BinAnswer.TooLarge}
        check("recyclebin:decision", got.SequenceEqual(wanted), String.Join(",", got.Select(Function(a) a.ToString())))

        ' The drive Windows is on, read only: its facts come back whole.
        Dim real = RecycleBin.Judge({New KeyValuePair(Of String, Long)(Environment.SystemDirectory, 0L)})
        Dim drive = If(real.Lost, real.Keeps)
        check("recyclebin:reads-system-drive", drive IsNot Nothing AndAlso drive.IsFixed AndAlso drive.BinAnswers,
              If(drive Is Nothing, "not read", $"{drive.Root} {real.Why}"))
        Dim unc = RecycleBin.Judge({New KeyValuePair(Of String, Long)("\\nas\photos\a.txt", 0L)})
        check("recyclebin:reads-network-path", unc.Why = BinAnswer.Network AndAlso unc.Keeps Is Nothing, unc.Why.ToString())
    End Sub

    ' The question's default answer is the one that deletes nothing.
    Private Function SafeByDefault(q As QuestionDialog) As Boolean
        Dim defaults = q.Answers.Where(Function(a) a.IsDefault).ToArray()
        Return defaults.Length = 1 AndAlso defaults(0).Role = AnswerRole.Cancel
    End Function

    Private Function Line(args As List(Of String)) As String
        Return If(args Is Nothing, "(not started)", String.Join(" ", args))
    End Function

    Private Function Permanent(args As List(Of String)) As Boolean
        Return args IsNot Nothing AndAlso args.Contains(PermanentDelete.Flag)
    End Function

    Private Function Silent(args As List(Of String), asked As List(Of QuestionDialog)) As Boolean
        Return args IsNot Nothing AndAlso Not Permanent(args) AndAlso asked.Count = 0
    End Function

    Private Sub CheckCompare(check As Action(Of String, Boolean, String), makeJob As Func(Of String, WpfJobPageView))
        Dim asked As New List(Of QuestionDialog)()
        Dim pick = 0
        Dim answer As Func(Of QuestionDialog, Integer) = Function(q)
                                                             asked.Add(q)
                                                             Return pick
                                                         End Function
        Dim start = Function(src As String, dst As String, rule As String, choice As Integer) As List(Of String)
                        Dim page = makeJob("rail_job_compare")
                        page.SetTargetForTest(src)
                        page.SetCompareForTest(dst, rule)
                        asked.Clear()
                        pick = choice
                        Return page.StartArgsForTest(answer)
                    End Function

        Dim kept = start("K:\Src", "K:\Dst", "del old", 0)
        check("recyclebin:compare-kept", Silent(kept, asked), Line(kept))
        Dim report = start("M:\Src", "M:\Dst", "", 0)
        check("recyclebin:compare-report-only", Silent(report, asked), Line(report))
        Dim unknown = start("Z:\Src", "Z:\Dst", "del source", 0)
        check("recyclebin:unknown-drive-never-permanent", Silent(unknown, asked), Line(unknown))

        Dim refused = start("M:\Src", "M:\Dst", "del source", 1)
        check("recyclebin:compare-gone-cancel",
              refused Is Nothing AndAlso asked.Count = 1 AndAlso asked(0).Id = "delete-without-bin" AndAlso SafeByDefault(asked(0)),
              Line(refused))
        Dim agreed = start("M:\Src", "M:\Dst", "del old", 0)
        check("recyclebin:compare-gone-agreed", Permanent(agreed) AndAlso asked.Count = 1, Line(agreed))

        ' A rule that deletes from one folder asks about that folder's drive alone.
        Dim sourceOnly = start("K:\Src", "M:\Dst", "del source", 0)
        check("recyclebin:compare-source-rule", Silent(sourceOnly, asked), Line(sourceOnly))
        Dim targetOnly = start("K:\Src", "M:\Dst", "del old target", 0)
        check("recyclebin:compare-target-rule", Permanent(targetOnly) AndAlso asked.Count = 1, Line(targetOnly))

        ' A rule over both folders, one with a Recycle Bin: never --permanent over that one.
        Dim toBin = start("K:\Src", "M:\Dst", "del old", 0)
        Dim questionOk = asked.Count = 1 AndAlso asked(0).Id = "delete-one-side" AndAlso SafeByDefault(asked(0))
        Dim forGood = start("K:\Src", "M:\Dst", "del old", 1)
        Dim neither = start("K:\Src", "M:\Dst", "del old", 2)
        check("recyclebin:compare-one-side",
              questionOk AndAlso Not Permanent(toBin) AndAlso Line(toBin).Contains("del old source") AndAlso
              Permanent(forGood) AndAlso Line(forGood).Contains("del old target") AndAlso neither Is Nothing,
              $"bin: {Line(toBin)} / gone: {Line(forGood)} / cancel: {Line(neither)}")
    End Sub

    Private Sub CheckDuplicates(check As Action(Of String, Boolean, String), makeJob As Func(Of String, WpfJobPageView))
        Dim asked As New List(Of QuestionDialog)()
        Dim pick = 0
        Dim answer As Func(Of QuestionDialog, Integer) = Function(q)
                                                             asked.Add(q)
                                                             Return pick
                                                         End Function
        Dim apply = Function(size As Long, choice As Integer, copies As String()) As List(Of String)
                        Dim group As New DuplicatePreviewGroup With {.Size = size, .Keeper = New DuplicatePreviewFile With {.Path = "K:\kept.bin", .Size = size}}
                        For Each p In copies
                            group.Victims.Add(New DuplicatePreviewFile With {.Path = p, .Size = size})
                        Next
                        Dim plan As New DuplicatePreviewPlan With {.DuplicateGroups = 1}
                        plan.Groups.Add(group)
                        asked.Clear()
                        pick = choice
                        Return makeJob("rail_job_duplicates").DupApplyArgsForTest(
                            New PendingDuplicateCleanup With {.Action = "del", .PlanPath = "K:\plan.json", .TargetPath = "M:\", .Plan = plan}, answer)
                    End Function

        Dim kept = apply(10, 0, {"K:\a.bin", "K:\b.bin"})
        check("recyclebin:duplicates-kept", Silent(kept, asked), Line(kept))
        Dim refused = apply(10, 1, {"M:\a.bin"})
        Dim refusedOk = refused Is Nothing AndAlso asked.Count = 1 AndAlso asked(0).Id = "delete-without-bin" AndAlso SafeByDefault(asked(0))
        Dim agreed = apply(10, 0, {"M:\a.bin"})
        check("recyclebin:duplicates-gone", refusedOk AndAlso Permanent(agreed), $"{Line(refused)} / {Line(agreed)}")
        Dim mixed = apply(10, 0, {"K:\a.bin", "M:\b.bin"})
        check("recyclebin:duplicates-mixed-drives",
              mixed Is Nothing AndAlso asked.Count = 1 AndAlso asked(0).Id = "delete-mixed-drives", Line(mixed))
        Dim large = apply(600000, 1, {"K:\a.bin", "K:\b.bin"})
        check("recyclebin:duplicates-too-large", large Is Nothing AndAlso asked.Count = 1, Line(large))
    End Sub

    Private Sub CheckSealed(check As Action(Of String, Boolean, String), makeJob As Func(Of String, WpfJobPageView))
        Dim asked As New List(Of QuestionDialog)()
        Dim pick = 0
        Dim answer As Func(Of QuestionDialog, Integer) = Function(q)
                                                             asked.Add(q)
                                                             Return pick
                                                         End Function
        Dim start = Function(jobId As String, target As String, disposition As String, delContainer As Boolean, choice As Integer) As List(Of String)
                        Dim page = makeJob(jobId)
                        page.SetTargetForTest(target)
                        page.SetFdsecDispositionForTest(disposition, delContainer:=delContainer)
                        asked.Clear()
                        pick = choice
                        Return page.StartArgsForTest(answer)
                    End Function

        Dim keep = start("rail_job_secure", "M:\Doc.txt", "keep", False, 0)
        Dim keepOk = Silent(keep, asked)
        Dim wipe = start("rail_job_secure", "M:\Doc.txt", "wipe", False, 0)
        Dim wipeOk = Silent(wipe, asked)
        Dim local = start("rail_job_secure", "K:\Doc.txt", "del", False, 0)
        check("recyclebin:secure-nothing-to-ask", keepOk AndAlso wipeOk AndAlso Silent(local, asked),
              $"{Line(keep)} / {Line(wipe)} / {Line(local)}")

        Dim refused = start("rail_job_secure", "M:\Doc.txt", "del", False, 1)
        Dim refusedOk = refused Is Nothing AndAlso asked.Count = 1 AndAlso SafeByDefault(asked(0))
        Dim agreed = start("rail_job_secure", "M:\Doc.txt", "del", False, 0)
        check("recyclebin:secure-gone", refusedOk AndAlso Permanent(agreed), $"{Line(refused)} / {Line(agreed)}")

        Dim stays = start("rail_job_unsecure", "\\nas\photos\Doc.fd-sec", "", False, 0)
        Dim staysOk = Silent(stays, asked)
        Dim stop_ = start("rail_job_unsecure", "\\nas\photos\Doc.fd-sec", "", True, 1)
        Dim stopOk = stop_ Is Nothing AndAlso asked.Count = 1 AndAlso SafeByDefault(asked(0))
        Dim goes = start("rail_job_unsecure", "\\nas\photos\Doc.fd-sec", "", True, 0)
        check("recyclebin:unsecure", staysOk AndAlso stopOk AndAlso Permanent(goes), $"{Line(stays)} / {Line(stop_)} / {Line(goes)}")
    End Sub

    ' The typed confirmations name the Recycle Bin in every language, and the questions fit.
    Private Sub CheckWords(check As Action(Of String, Boolean, String), host As FileDoKitHost)
        Dim binWord As New Dictionary(Of String, String) From {
            {"en", "Recycle Bin"}, {"ru", "Корзин"}, {"uk", "Кошик"}, {"de", "Papierkorb"}, {"fr", "Corbeille"}}
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedTheme = host.ThemeOverride
        Try
            For Each lang In Localization.Languages
                ShellSettings.LanguageOverride = lang
                Localization.ResetShellDict()
                host.ThemeOverride = "light"
                Dim dict = Localization.GetDict(lang)
                Dim silent = New String() {"shell_dup_delete_confirm", "shell_cmp_delete_confirm", "shell_cmd_delete_confirm"}.
                    Where(Function(k) Not dict(k).Contains(binWord(lang))).ToList()
                check("recyclebin:words:" & lang, silent.Count = 0, String.Join(", ", silent))

                Dim why = Localization.Format(dict("shell_nobin_drive"), "E:\")
                Dim dialogs = New QuestionDialog() {
                    DestructiveDialogs.DeleteWithoutBin(dict, why, Localization.Format(dict("shell_nobin_secure_fmt"), "E:\Documents\report.docx")),
                    DestructiveDialogs.DeleteOneSide(dict, why, "D:\Photos", "source", "target"),
                    DestructiveDialogs.DeleteOneSide(dict, why, "D:\Photos", "target", "source"),
                    DestructiveDialogs.DeleteOnMixedDrives(dict, "E:\", "C:\")}
                Dim scene As New ProbeScene With {
                    .Language = lang, .Theme = "light", .Profile = KitProfile.Compact,
                    .ScalePercent = 100, .SetId = "unpackaged", .State = "default"}
                Dim faults As New List(Of ProbeFault)()
                For Each d In dialogs
                    faults.AddRange(LayoutProbe.CheckDialog(d, scene, host))
                    SelfTest.DrainIdleForProbe()
                Next
                check("recyclebin:dialogs:" & lang, faults.Count = 0, String.Join(" | ", faults.Select(Function(f) f.ToString())))
            Next
            SelfTest.DrainIdleForProbe(collect:=True)
        Finally
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            host.ThemeOverride = savedTheme
        End Try
    End Sub

End Module
