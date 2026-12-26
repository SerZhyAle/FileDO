Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text
Imports System.Text.Json.Nodes
Imports System.Windows.Automation

' Checksum files in Commander (FILEDO-1071): create a list over the selection, verify a list into a grouped
' result window, compare one file with a checksum on the clipboard. All hashing is FileDO's "hash"; its list
' format stays as it is, so an .sfv list is rewritten into a temporary standard list before the check.
' A list is never overwritten: FileDO refuses an existing one and Commander never passes --force.
Partial Public NotInheritable Class CommanderWindow

    Private Sub AttachChecksumActions()
        Attach("tool.hashCreate", Sub(c) CreateChecksums(c))
        Attach("tool.hashVerify", Sub(c) VerifyChecksums(c.Paths(0)))
        Attach("tool.hashCompare", Sub(c) CompareWithClipboard(c.Paths(0)))
        Actions.Find("tool.hashVerify").FileKinds = ChecksumCommands.ListKinds
        Actions.Find("tool.hashCompare").MaxItems = 1
        Actions.Find("tool.hashCompare").IsEnabled = Function() ChecksumCommands.ClipboardHash(ClipboardText()) IsNot Nothing
    End Sub

    Private Shared Function ClipboardText() As String
        Try
            Return If(Clipboard.ContainsText(), Clipboard.GetText(), "")
        Catch
            Return ""
        End Try
    End Function

    ' ---- create -----------------------------------------------------------------------------------

    Private Sub CreateChecksums(c As ActionContext)
        Dim host = If(c.Host, ActiveHost)
        Dim paths = c.Paths.ToList()
        If paths.Count = 0 Then Return
        Dim common = ChecksumCommands.CommonFolder(paths)
        If common Is Nothing Then
            ShowNote(host, TT("sum.oneDrive"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim other = If(OtherHost.View.Folder, "")
        If Places.IsInsideArchive(other) OrElse SecretPlace.IsInside(other) OrElse Not Directory.Exists(other) Then other = Nothing

        Dim w = MakeWindow(Actions.Find("tool.hashCreate").Name(LanguageCode), AddressOf Role)
        w.Owner = Me
        w.FontFamily = FontFamily
        Dim stack As New StackPanel() With {.Margin = New Thickness(12), .MinWidth = 380}
        stack.Children.Add(New TextBlock() With {.Text = ItemsText(paths), .Margin = New Thickness(0, 0, 0, 8),
                                                 .MaxWidth = 520, .TextWrapping = TextWrapping.Wrap})
        stack.Children.Add(New TextBlock() With {.Text = TT("sum.algorithm")})
        Dim algorithm As New ComboBox() With {.Margin = New Thickness(0, 2, 0, 8)}
        For Each label In {"SHA-256", "SHA-1", "MD5", "CRC32"}
            algorithm.Items.Add(label)
        Next
        algorithm.SelectedIndex = 0
        AutomationProperties.SetName(algorithm, TT("sum.algorithm"))
        stack.Children.Add(algorithm)
        Dim radio = Function(key As String, group As String, chosen As Boolean) As RadioButton
                        Dim b As New RadioButton() With {.Content = TT(key), .GroupName = group, .IsChecked = chosen,
                                                         .Foreground = Role("TextPrimary"), .Margin = New Thickness(0, 2, 0, 2)}
                        stack.Children.Add(b)
                        Return b
                    End Function
        Dim combined = radio("sum.combined", "shape", True)
        Dim perItem = radio("sum.perItem", "shape", False)
        perItem.IsEnabled = paths.Count > 1
        stack.Children.Add(New Separator() With {.Margin = New Thickness(0, 4, 0, 4)})
        Dim beside = radio("sum.beside", "place", True)
        Dim inOther = radio("sum.other", "place", False)
        inOther.IsEnabled = other IsNot Nothing
        Dim ok = MakeButton(TT("sum.create"), AddressOf Role)
        Dim cancel = MakeButton(CommanderText.T("hed.cancel", LanguageCode), AddressOf Role)
        ok.IsDefault = True
        cancel.IsCancel = True
        AddHandler ok.Click, Sub() w.DialogResult = True
        stack.Children.Add(ButtonRow(ok, cancel))
        w.Content = stack
        ChecksumHelpKey(w)
        If w.ShowDialog() <> True Then Return

        Dim algo = {"sha256", "sha1", "md5", "crc32"}(Math.Max(0, algorithm.SelectedIndex))
        Dim jobs = ChecksumCommands.CreatePlan(paths, algo, perItem.IsChecked.GetValueOrDefault(),
                                               If(inOther.IsChecked.GetValueOrDefault(), other, Nothing))
        Dim taken = jobs.Select(Function(j) j.Item2).Where(Function(f) File.Exists(f) OrElse Directory.Exists(f)).ToList()
        If taken.Count > 0 Then
            ShowNote(host, TF("sum.exists", String.Join(", ", taken.Select(Function(f) Path.GetFileName(f)))), tone:=PanelInfoTone.[Error])
            Return
        End If
        If jobs.Select(Function(j) j.Item2).Distinct(StringComparer.OrdinalIgnoreCase).Count() <> jobs.Count Then
            ShowNote(host, TT("sum.sameName"), tone:=PanelInfoTone.[Error])
            Return
        End If
        For Each job In jobs
            Dim listFile = _runStore.PathOf(_runStore.NewId(), ".tool.txt")
            JobPlanner.WriteList(listFile, job.Item1)
            ToolJob(c, ChecksumCommands.Write(listFile, algo, job.Item2))
        Next
    End Sub

    ' ---- verify -----------------------------------------------------------------------------------

    ' A checksum file Enter opens as a check rather than as text.
    Private Function OpenAsChecksumList(c As ActionContext) As Boolean
        If c.Paths.Count <> 1 OrElse Places.IsInsideArchive(c.Folder) Then Return False
        If Not ChecksumCommands.IsListName(c.Paths(0)) OrElse Not File.Exists(c.Paths(0)) Then Return False
        VerifyChecksums(c.Paths(0))
        Return True
    End Function

    Friend Sub VerifyChecksums(listPath As String)
        Dim folder = Path.GetDirectoryName(listPath)
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) Then
            ShowNote(ActiveHost, TT("sum.noFileDo"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim sfv = String.Equals(Path.GetExtension(listPath), ".sfv", StringComparison.OrdinalIgnoreCase)
        Dim converted = If(sfv, _runStore.PathOf(_runStore.NewId(), ".sfv.txt"), Nothing)
        Dim name = Path.GetFileName(listPath)
        StartSevenZipJob(TF("sum.run.verify", name), listPath, True,
            Function(token)
                Dim command As New List(Of String) From {"hash", folder, "--check", If(converted, listPath), "--json"}
                Dim sfvLines As List(Of String) = Nothing
                If sfv Then
                    Dim unread As New List(Of Integer)()
                    Dim lines = ChecksumCommands.FromSfv(File.ReadAllLines(listPath), unread)
                    ' A line that cannot be read stops the check: the rest must not pass for the whole list.
                    If unread.Count > 0 OrElse lines.Count = 0 Then
                        Dim said = If(unread.Count > 0, TF("sum.badLines", name, String.Join(", ", unread.Take(20))), TF("sum.empty", name))
                        Return New SevenZipOutcome() With {.Problem = said, .Done = Sub() ShowChecksumProblem(name, said)}
                    End If
                    sfvLines = lines
                    File.WriteAllLines(converted, lines, New UTF8Encoding(False))
                    command.Add("--crc32")
                End If
                Dim code = 0
                Dim answer = Places.RunFileDo(exe, command, token, TimeSpan.FromDays(7), code)
                If converted IsNot Nothing Then SecretPlace.TryDelete(converted)
                If token.IsCancellationRequested Then Return New SevenZipOutcome() With {.Stopped = True}
                Dim data = TryCast(TryCast(answer, JsonObject)?("data"), JsonObject)
                Dim listed As New List(Of String)()
                If data?("unreadable") IsNot Nothing Then listed = ChecksumCommands.ListedNames(If(sfvLines, CType(File.ReadAllLines(listPath), IEnumerable(Of String))))
                Dim result = ChecksumCommands.ResultOf(answer, listed)
                If result Is Nothing Then
                    Dim said = TF("sum.failed", name, Places.ProblemOf(answer, code))
                    Return New SevenZipOutcome() With {.Problem = said, .Done = Sub() ShowChecksumProblem(name, said)}
                End If
                Return New SevenZipOutcome() With {.Done = Sub() ShowChecksumResult(name, folder, result)}
            End Function, "hash")
    End Sub

    Private Sub ShowChecksumProblem(name As String, said As String)
        Dim w = ChecksumWindow(name)
        Dim stack As New StackPanel() With {.Margin = New Thickness(12)}
        stack.Children.Add(New TextBlock() With {.Text = TT("sum.notChecked"), .FontWeight = FontWeights.Bold})
        stack.Children.Add(New TextBlock() With {.Text = said, .MaxWidth = 640, .TextWrapping = TextWrapping.Wrap,
                                                 .Margin = New Thickness(0, 8, 0, 0)})
        Dim close = MakeButton(TT("sum.close"), AddressOf Role)
        close.IsCancel = True
        AddHandler close.Click, Sub() w.Close()
        stack.Children.Add(ButtonRow(close))
        w.Content = stack
        w.Show()
    End Sub

    Private Function ChecksumWindow(title As String) As Window
        Dim w = MakeWindow(title, AddressOf Role)
        If IsVisible Then w.Owner = Me
        w.FontFamily = FontFamily
        ChecksumHelpKey(w)
        Return w
    End Function

    Private Sub ChecksumHelpKey(w As Window)
        AddHandler w.PreviewKeyDown,
            Sub(s, e)
                If e.Key <> Key.F1 OrElse Keyboard.Modifiers <> ModifierKeys.None Then Return
                e.Handled = True
                If Not e.IsRepeat Then CommanderHelp.OpenPage(w, CommanderHelpContent.Tools, LanguageCode)
            End Sub
    End Sub

    Private Sub ShowChecksumResult(name As String, folder As String, result As ChecksumResult)
        Dim w = ChecksumWindow(name)
        w.SizeToContent = SizeToContent.Height
        w.ResizeMode = ResizeMode.CanResizeWithGrip
        w.Width = Math.Min(720, SystemParameters.WorkArea.Width * 0.8)
        w.MaxHeight = SystemParameters.WorkArea.Height * 0.8
        Dim body As New DockPanel() With {.Margin = New Thickness(12)}
        Dim head As New TextBlock() With {
            .Text = TT(If(result.Passed, "sum.passed", "sum.notPassed")) & Environment.NewLine &
                    TF("sum.counts", result.Matched.Count, result.Differed.Count, result.Missing.Count, result.Unreadable.Count),
            .FontWeight = FontWeights.Bold, .TextWrapping = TextWrapping.Wrap, .Margin = New Thickness(0, 0, 0, 8)}
        DockPanel.SetDock(head, Dock.Top)
        body.Children.Add(head)

        Dim list As New ListBox() With {.Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary")}
        AutomationProperties.SetName(list, name)
        ' What needs a look comes first.
        For Each group In {Tuple.Create("sum.group.differed", result.Differed), Tuple.Create("sum.group.missing", result.Missing),
                           Tuple.Create("sum.group.unreadable", result.Unreadable), Tuple.Create("sum.group.ok", result.Matched)}
            If group.Item2.Count = 0 Then Continue For
            list.Items.Add(New ListBoxItem() With {.Content = TT(group.Item1) & " (" & group.Item2.Count.ToString() & ")",
                                                   .FontWeight = FontWeights.Bold, .Focusable = False, .IsHitTestVisible = False})
            For Each rel In group.Item2
                list.Items.Add(New ListBoxItem() With {.Content = New TextBlock() With {.Text = rel}, .Tag = rel,
                                                       .Padding = New Thickness(16, 1, 4, 1)})
            Next
        Next

        Dim jump = MakeButton(TT("sum.jump"), AddressOf Role)
        Dim send = MakeButton(TT("sum.toList"), AddressOf Role)
        Dim close = MakeButton(TT("sum.close"), AddressOf Role)
        close.IsCancel = True
        jump.IsEnabled = False
        send.IsEnabled = result.Differed.Count + result.Missing.Count > 0
        Dim go = Sub()
                     Dim rel = TryCast(TryCast(list.SelectedItem, ListBoxItem)?.Tag, String)
                     If rel Is Nothing Then Return
                     Dim full = ChecksumCommands.Under(folder, rel)
                     Dim parent = Path.GetDirectoryName(full)
                     If String.IsNullOrEmpty(parent) OrElse Not Directory.Exists(parent) Then Return
                     ActiveHost.NavigateTo(parent, Path.GetFileName(full))
                     Activate()
                     ActiveHost.View.List.Focus()
                 End Sub
        AddHandler list.SelectionChanged, Sub() jump.IsEnabled = TryCast(list.SelectedItem, ListBoxItem)?.Tag IsNot Nothing
        AddHandler list.MouseDoubleClick, Sub() go()
        AddHandler jump.Click, Sub() go()
        AddHandler send.Click, Sub()
                                   Dim paths = result.Differed.Concat(result.Missing).Select(Function(r) ChecksumCommands.Under(folder, r)).ToList()
                                   FeedToWorkingList(ActiveHost, TF("sum.listName", name), paths)
                                   Activate()
                               End Sub
        AddHandler close.Click, Sub() w.Close()
        Dim row = ButtonRow(jump, send, close)
        DockPanel.SetDock(row, Dock.Bottom)
        body.Children.Add(row)
        body.Children.Add(list)
        w.Content = body
        w.Show()
    End Sub

    ' ---- compare with the clipboard ---------------------------------------------------------------

    Friend Sub CompareWithClipboard(filePath As String)
        Dim wanted = ChecksumCommands.ClipboardHash(ClipboardText())
        If wanted Is Nothing Then
            ShowNote(ActiveHost, TT("sum.noClip"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim exe = FileDoExe()
        If String.IsNullOrEmpty(exe) Then
            ShowNote(ActiveHost, TT("sum.noFileDo"), tone:=PanelInfoTone.[Error])
            Return
        End If
        Dim name = Path.GetFileName(filePath)
        StartSevenZipJob(TF("sum.run.compare", name), filePath, True,
            Function(token)
                Dim code = 0
                Dim answer = Places.RunFileDo(exe, {"hash", filePath, "--algo", wanted.Item1, "--expect", wanted.Item2, "--json"},
                                              token, TimeSpan.FromDays(7), code)
                If token.IsCancellationRequested Then Return New SevenZipOutcome() With {.Stopped = True}
                Dim data = TryCast(TryCast(answer, JsonObject)?("data"), JsonObject)
                If data Is Nothing OrElse data("match") Is Nothing Then
                    Dim said = TF("sum.failed", name, Places.ProblemOf(answer, code))
                    Return New SevenZipOutcome() With {.Problem = said, .Done = Sub() ShowChecksumProblem(name, said)}
                End If
                Dim match = data("match").GetValue(Of Boolean)()
                Dim actual = If(data("actual")?.ToString(), "")
                Return New SevenZipOutcome() With {.Done = Sub() ShowChecksumVerdict(name, wanted.Item1, wanted.Item2, actual, match)}
            End Function, "hash")
    End Sub

    Private Sub ShowChecksumVerdict(name As String, algo As String, expected As String, actual As String, match As Boolean)
        Dim w = ChecksumWindow(name)
        Dim stack As New StackPanel() With {.Margin = New Thickness(16)}
        stack.Children.Add(New TextBlock() With {.Text = TT(If(match, "sum.match", "sum.mismatch")), .FontWeight = FontWeights.Bold,
                                                 .FontSize = FontSize * 1.8})
        stack.Children.Add(New TextBlock() With {.Text = name & " - " & algo.ToUpperInvariant(), .Margin = New Thickness(0, 4, 0, 8)})
        For Each pair In {Tuple.Create("sum.expected", expected), Tuple.Create("sum.actual", actual)}
            stack.Children.Add(New TextBlock() With {.Text = TT(pair.Item1)})
            stack.Children.Add(New TextBox() With {.Text = pair.Item2, .IsReadOnly = True, .BorderThickness = New Thickness(0),
                                                   .Background = Role("SurfaceSunken"), .Foreground = Role("TextPrimary"),
                                                   .Margin = New Thickness(0, 0, 0, 4)})
        Next
        Dim close = MakeButton(TT("sum.close"), AddressOf Role)
        close.IsCancel = True
        close.IsDefault = True
        AddHandler close.Click, Sub() w.Close()
        stack.Children.Add(ButtonRow(close))
        w.Content = stack
        w.Show()
    End Sub
End Class

' What one check found; paths are relative to the list's folder.
Public NotInheritable Class ChecksumResult
    Public ReadOnly Matched As New List(Of String)()
    Public ReadOnly Differed As New List(Of String)()
    Public ReadOnly Missing As New List(Of String)()
    Public ReadOnly Unreadable As New List(Of String)()

    Public ReadOnly Property Passed As Boolean
        Get
            Return Matched.Count > 0 AndAlso Differed.Count = 0 AndAlso Missing.Count = 0 AndAlso Unreadable.Count = 0
        End Get
    End Property
End Class

' The pure part of the checksum workflows (FILEDO-1071).
Public Module ChecksumCommands

    Public ReadOnly ListKinds As String() = {"sha256", "sha1", "md5", "crc32", "sfv"}

    Public Function IsListName(p As String) As Boolean
        Return ListKinds.Contains(Path.GetExtension(If(p, "")).TrimStart("."c).ToLowerInvariant())
    End Function

    ' A clipboard text that is one checksum, with or without an "sha256:" style prefix: (algorithm, hex).
    Public Function ClipboardHash(text As String) As Tuple(Of String, String)
        Dim s = If(text, "").Trim()
        If s.Length > 200 Then Return Nothing
        Dim prefix As String = Nothing
        Dim colon = s.IndexOf(":"c)
        If colon > 0 Then
            prefix = s.Substring(0, colon).Replace("-", "").ToLowerInvariant()
            s = s.Substring(colon + 1).Trim()
        End If
        If s.Length = 0 OrElse Not s.All(Function(ch) Uri.IsHexDigit(ch)) Then Return Nothing
        Dim algo = If(s.Length = 64, "sha256", If(s.Length = 40, "sha1", If(s.Length = 32, "md5", If(s.Length = 8, "crc32", Nothing))))
        If algo Is Nothing OrElse (prefix IsNot Nothing AndAlso prefix <> algo) Then Return Nothing
        Return Tuple.Create(algo, s)
    End Function

    ' "name hex" lines of an .sfv list as the standard "hex  name" lines; unread takes the other line numbers.
    Public Function FromSfv(lines As IEnumerable(Of String), unread As List(Of Integer)) As List(Of String)
        Dim result As New List(Of String)()
        Dim number = 0
        For Each raw In lines
            number += 1
            Dim line = raw.TrimEnd()
            If line.Length = 0 OrElse line.TrimStart().StartsWith(";", StringComparison.Ordinal) Then Continue For
            Dim cut = line.LastIndexOfAny({" "c, ChrW(9)})
            Dim hex = If(cut > 0, line.Substring(cut + 1), "")
            If hex.Length <> 8 OrElse Not hex.All(Function(ch) Uri.IsHexDigit(ch)) Then
                unread.Add(number)
                Continue For
            End If
            result.Add(hex & "  " & line.Substring(0, cut).TrimEnd())
        Next
        Return result
    End Function

    ' The deepest folder that holds every path; Nothing when they are on different drives.
    Public Function CommonFolder(paths As IList(Of String)) As String
        Dim common = Path.GetDirectoryName(paths(0).TrimEnd("\"c))
        For Each p In paths
            Dim parent = Path.GetDirectoryName(p.TrimEnd("\"c))
            While common IsNot Nothing AndAlso parent IsNot Nothing AndAlso
                  Not (parent.TrimEnd("\"c) & "\").StartsWith(common.TrimEnd("\"c) & "\", StringComparison.OrdinalIgnoreCase)
                common = Path.GetDirectoryName(common)
            End While
            If parent Is Nothing Then Return Nothing
        Next
        Return common
    End Function

    ' The lists to write: (the items of one list, the list file). folder Nothing = beside the items.
    Public Function CreatePlan(paths As IList(Of String), algo As String, perItem As Boolean, folder As String) As List(Of Tuple(Of List(Of String), String))
        Dim leaf = Function(p As String) Path.GetFileName(p.TrimEnd("\"c))
        If perItem Then
            Return paths.Select(Function(p) Tuple.Create(New List(Of String) From {p},
                                    Path.Combine(If(folder, Path.GetDirectoryName(p.TrimEnd("\"c))), leaf(p) & "." & algo))).ToList()
        End If
        Dim common = CommonFolder(paths)
        Dim name = If(paths.Count = 1, leaf(paths(0)), leaf(common))
        If String.IsNullOrEmpty(name) Then name = "checksums"
        Return New List(Of Tuple(Of List(Of String), String)) From {
            Tuple.Create(paths.ToList(), Path.Combine(If(folder, common), name & "." & algo))}
    End Function

    Public Function Write(listFile As String, algo As String, output As String) As List(Of String)
        Return New List(Of String) From {"hash", "--items-from", listFile, "--algo", algo, "--write", output}
    End Function

    ' The paths a standard "hex  name" list names, with "/" between names as FileDO answers them.
    Public Function ListedNames(lines As IEnumerable(Of String)) As List(Of String)
        Dim result As New List(Of String)()
        For Each raw In lines
            Dim line = raw.TrimStart(" "c, ChrW(9), ChrW(&HFEFF)).TrimEnd()
            If line.Length = 0 OrElse line.StartsWith("#", StringComparison.Ordinal) Then Continue For
            Dim cut = line.IndexOfAny({" "c, ChrW(9)})
            If cut <= 0 Then Continue For
            Dim name = line.Substring(cut + 1)
            If name.StartsWith(" ", StringComparison.Ordinal) OrElse name.StartsWith("*", StringComparison.Ordinal) Then name = name.Substring(1)
            name = name.Replace("\"c, "/"c)
            While name.StartsWith("./", StringComparison.Ordinal)
                name = name.Substring(2)
            End While
            If name.Length > 0 Then result.Add(name)
        Next
        Return result
    End Function

    Public Function Under(folder As String, rel As String) As String
        Return Path.Combine(folder, rel.Replace("/"c, "\"c))
    End Function

    ' FileDO's check answer as the window's groups; Nothing when no check happened. Files the list does not
    ' name are left out, and so is an unreadable place that holds none of the listed files.
    Public Function ResultOf(answer As JsonNode, listed As IEnumerable(Of String)) As ChecksumResult
        Dim data = TryCast(TryCast(answer, JsonObject)?("data"), JsonObject)
        Dim matched = TryCast(data?("matched"), JsonArray)
        If matched Is Nothing Then Return Nothing
        Dim result As New ChecksumResult()
        result.Matched.AddRange(matched.Select(Function(n) n.ToString()))
        For Each n In If(TryCast(data("differed"), JsonArray), New JsonArray())
            result.Differed.Add(n("path").ToString())
        Next
        For Each n In If(TryCast(data("missing"), JsonArray), New JsonArray())
            result.Missing.Add(n.ToString())
        Next
        Dim names = If(listed, Enumerable.Empty(Of String)()).ToList()
        For Each n In If(TryCast(data("unreadable"), JsonArray), New JsonArray())
            Dim p = n("path").ToString()
            ' The listed file itself, a folder holding one, or the list's own folder (a full path).
            If Path.IsPathRooted(p) OrElse names.Any(Function(x) String.Equals(x, p, StringComparison.OrdinalIgnoreCase) OrElse
                                                     x.StartsWith(p & "/", StringComparison.OrdinalIgnoreCase)) Then result.Unreadable.Add(p)
        Next
        Return result
    End Function
End Module
