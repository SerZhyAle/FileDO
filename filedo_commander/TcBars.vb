Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json
Imports System.Text.Json.Nodes

' Reading Total Commander's bars and user commands (FILEDO-0436), only reading: the top bar, the five
' category bars Alt+1..Alt+5 switch to (with their sub-bars), the vertical bar between the panels and
' the user commands. The "alternative programs" bar (Alt+6) and the topic sub-bars come in as sub-bars
' of the bars they hang from. A preview says what maps cleanly, which buttons FileDO now does itself
' (offered as swaps), which buttons start a stale copy of one of the owner's programs (offered as a swap
' to the copy in use) and which programs are missing on this PC. "Take in" puts the chosen bars and the
' user commands in place through the bar library; Undo puts back what was there.
' Names and paths read here appear only on screen; Counts is the only part safe for logs and evidence.

Public Enum TcSwapKind
    FileDoDoesIt
    StaleCopy
End Enum

' One offered swap: the button as read and what it would run instead. Chosen = taken on "Take in".
Public NotInheritable Class TcSwap
    Public Property Kind As TcSwapKind
    Public Property Item As BarItem
    Public Property FromProgram As String = ""
    Public Property ToKind As ButtonKind
    Public Property ToTarget As String = ""
    Public Property Chosen As Boolean = True

    Public Function Line() As String
        Dim from = Path.GetFileName(FromProgram)
        Return If(Kind = TcSwapKind.FileDoDoesIt,
                  String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.swapBuiltin"), from, ToTarget),
                  String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.swapCopy"), from, ToTarget))
    End Function
End Class

Public Enum TcAppStatus
    Available
    ElevationRequired
    Missing
    Unresolved
End Enum

Public NotInheritable Class TcAppCommand
    Public Property SourceLabel As String = ""
    Public Property Program As String = ""
    Public Property Parameters As String = ""
    Public Property WorkingFolder As String = ""
    Public Property RunAsAdmin As Boolean
    Public Property Status As TcAppStatus
    Public Property ResolvedPath As String = ""
    Public Property Reason As String = ""

    Public Function Line() As String
        Dim p = If(String.IsNullOrEmpty(Parameters), "-", Parameters)
        Dim d = If(String.IsNullOrEmpty(WorkingFolder), "-", WorkingFolder)
        Select Case Status
            Case TcAppStatus.Available
                Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.app.available"), SourceLabel, Program, p, d)
            Case TcAppStatus.ElevationRequired
                Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.app.elevation"), SourceLabel, Program, p, d)
            Case TcAppStatus.Missing
                Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.app.missing"), SourceLabel, Program, Reason)
            Case Else
                Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.app.unresolved"), SourceLabel, Program, Reason)
        End Select
    End Function
End Class

' Everything read from Total Commander's bars and user commands.
Public NotInheritable Class TcBarSet
    Public Property MainFile As String = ""
    Public ReadOnly Property Bars As New List(Of CommandBar)()
    Public ReadOnly Property UserCommands As New List(Of UserCommand)()
    Public ReadOnly Property Applications As New List(Of TcAppCommand)()
    Public ReadOnly Property Swaps As New List(Of TcSwap)()
    ' Programs on the bars that are not on this PC (each once).
    Public ReadOnly Property Missing As New List(Of String)()
    ' Buttons and commands not taken, with the reason.
    Public ReadOnly Property Dropped As New List(Of String)()
    Public ReadOnly Property NotRead As New List(Of String)()
    ' Buttons the owner added by dropping a program on the bar: their tooltip is the bare program name.
    Public Property OwnButtons As Integer
    Public Property SubBars As Integer
    Public Property Buttons As Integer
    Public Property Separators As Integer
    ' Buttons that switch to a bar already laid out elsewhere (kept out, so no bar is copied twice).
    Public Property Links As Integer

    Public Function BarAt(place As BarPlace, Optional slot As Integer = 0) As CommandBar
        Return Bars.FirstOrDefault(Function(b) b.Place = place AndAlso b.Slot = slot)
    End Function

    ' Counts only (no names, no paths): safe for logs and evidence.
    Public Function Counts() As JsonObject
        Return New JsonObject From {
            {"topBar", BarAt(BarPlace.Top) IsNot Nothing},
            {"categoryBars", Bars.Where(Function(b) b.Place = BarPlace.Category).Count()},
            {"verticalBar", BarAt(BarPlace.Center) IsNot Nothing},
            {"buttons", Buttons}, {"separators", Separators}, {"subBars", SubBars}, {"barLinks", Links}, {"ownButtons", OwnButtons},
            {"userCommands", UserCommands.Count},
            {"applications", Applications.Count},
            {"swapsFileDo", Swaps.Where(Function(s) s.Kind = TcSwapKind.FileDoDoesIt).Count()},
            {"swapsStaleCopy", Swaps.Where(Function(s) s.Kind = TcSwapKind.StaleCopy).Count()},
            {"missingPrograms", Missing.Count}, {"dropped", Dropped.Count}, {"notRead", NotRead.Count}}
    End Function

    ' The preview the window shows. Names appear here only, on screen.
    Public Function PreviewLines() As List(Of String)
        Dim lines As New List(Of String)()
        For Each bar In Bars
            lines.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.barItems"), bar.DisplayName(), bar.Items.Count))
        Next
        lines.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.summary"), Buttons, SubBars, OwnButtons))
        lines.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.ucmd.count"), UserCommands.Count))
        For Each app In Applications
            lines.Add(app.Line())
        Next
        For Each s In Swaps
            lines.Add(s.Line())
        Next
        For Each m In Missing
            lines.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.missing"), m))
        Next
        For Each d In Dropped
            lines.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.ucmd.notTaken"), d))
        Next
        For Each n In NotRead
            lines.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.ucmd.notRead"), n))
        Next
        Return lines
    End Function
End Class

Public NotInheritable Class TcBarReader

    Public Const UserCommandsFile As String = "usercmd.ini"
    Public Const DefaultTopBar As String = "default.bar"
    Public Const DefaultVerticalBar As String = "vertical.bar"
    Private Const MaxDepth As Integer = 8

    ' Programs FileDO now does itself: a part of the program's file name -> the FileDO command. The
    ' first match wins, so the more particular names stand first.
    Private Shared ReadOnly SwapTable As (Part As String, Command As String)() = {
        ("secdel", "wipe"), ("teracopy", "copy"), ("kremlin", "secure"), ("fastcopy", "fastcopy"),
        ("antidupl", "check-duplicates"), ("dupeguru", "check-duplicates")}

    Private ReadOnly _folder As String
    Private ReadOnly _inUse As IDictionary(Of String, String)
    Private ReadOnly _exists As Func(Of String, Boolean)
    Private ReadOnly _set As New TcBarSet()
    Private ReadOnly _tcCommands As New Dictionary(Of String, Dictionary(Of String, String))(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _missing As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
    ' The sub-bar each bar file became.
    Private ReadOnly _subBars As New Dictionary(Of String, BarItem)(StringComparer.OrdinalIgnoreCase)
    ' Bar files already laid out in this read.
    Private ReadOnly _placed As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

    Private Sub New(folder As String, inUse As IDictionary(Of String, String), exists As Func(Of String, Boolean))
        _folder = folder
        _inUse = If(inUse, New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase))
        _exists = If(exists, New Func(Of String, Boolean)(Function(p) ProgramLocator.Find(p) IsNot Nothing))
    End Sub

    ' Reads the bars and user commands the main settings file names. inUse: a program's file name -> the
    ' copy of it in use (the owner's programs found on this PC); exists: whether a program is on this PC.
    ' Nothing, with a plain reason in problem, when the main file cannot be read or is not Total Commander's.
    Public Shared Function Read(mainFile As String, ByRef problem As String,
                                Optional inUse As IDictionary(Of String, String) = Nothing,
                                Optional exists As Func(Of String, Boolean) = Nothing) As TcBarSet
        problem = Nothing
        Dim unreadable As String = Nothing
        Dim main = TcIni.Load(mainFile, problem, unreadable)
        If main Is Nothing Then
            problem = If(unreadable Is Nothing, CommanderText.T("tc.bars.notSettingsFile"),
                         String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.settingsUnreadable"), unreadable))
            Return Nothing
        End If
        If Not (main.HasSection("Configuration") OrElse main.HasSection("Buttonbar") OrElse main.HasSection("Shortcuts")) Then
            problem = CommanderText.T("tc.bars.notSettingsFile")
            Return Nothing
        End If
        Dim folder = Path.GetDirectoryName(Path.GetFullPath(mainFile))
        Dim r As New TcBarReader(folder, inUse, exists)
        r._set.MainFile = mainFile
        r.ReadUserCommands()
        Dim scratch As New TcSettings()
        Dim sect = Function(name As String) TcReader.Section(main, name, folder, scratch)

        r.AddBar(main.Value("Buttonbar", "Buttonbar"), DefaultTopBar, BarPlace.Top, 0, "tc-top", "Total Commander")
        ' Alt+1..Alt+5 switch to the category bars, Alt+6 to the alternative-programs bar.
        Dim keyed As New Dictionary(Of Integer, String)()
        For Each p In sect("Shortcuts")
            Dim m = Text.RegularExpressions.Regex.Match(p.Key.Trim(), "^A\+([1-6])$", Text.RegularExpressions.RegexOptions.IgnoreCase)
            If Not m.Success Then Continue For
            Dim target = r.OpenBarTarget(p.Value.Trim())
            If target IsNot Nothing Then keyed(Integer.Parse(m.Groups(1).Value, Globalization.CultureInfo.InvariantCulture)) = target
        Next
        For slot = 1 To BarLibrary.CategoryCount
            Dim file As String = Nothing
            If keyed.TryGetValue(slot, file) Then r.AddBar(file, Nothing, BarPlace.Category, slot, "tc-bar-" & slot, Nothing)
        Next
        Dim altFile As String = Nothing
        If keyed.TryGetValue(6, altFile) Then r.HangAlternative(altFile)
        r.AddBar(main.Value("ButtonbarVertical", "Buttonbar"), DefaultVerticalBar, BarPlace.Center, 0, "tc-vertical", "Total Commander vertical")
        r.KeyBars(sect("Shortcuts"))
        r._set.NotRead.AddRange(scratch.NotRead)
        r._set.Missing.AddRange(r._missing.OrderBy(Function(x) x, StringComparer.OrdinalIgnoreCase))
        Return r._set
    End Function

    ' Reads a single Total Commander .bar file into BarItem entries (FILEDO-1622). Nothing with a plain
    ' reason in problem when the file cannot be read or is not a Total Commander bar file.
    Public Shared Function ReadBarItems(barFile As String, ByRef problem As String,
                                        Optional inUse As IDictionary(Of String, String) = Nothing,
                                        Optional exists As Func(Of String, Boolean) = Nothing) As List(Of BarItem)
        problem = Nothing
        If String.IsNullOrWhiteSpace(barFile) Then
            problem = NotReadLine("", Nothing, "tc.bars.notRead.notThere")
            Return Nothing
        End If
        Dim full = SafeFull(barFile)
        Dim folder = If(Path.GetDirectoryName(full), "")
        Dim r As New TcBarReader(folder, inUse, exists)
        r.ReadUserCommands()
        r._placed.Add(full)
        Dim items = r.ReadBarFile(full, 0, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
        If items Is Nothing Then
            problem = If(r._set.NotRead.FirstOrDefault(), NotReadLine(Path.GetFileName(full), Nothing, "tc.bars.notRead.notBar"))
            Return Nothing
        End If
        Return items
    End Function

    ' ---- user commands ----------------------------------------------------------------------------

    Private Sub ReadUserCommands()
        Dim file = Path.Combine(_folder, UserCommandsFile)
        If Not IO.File.Exists(file) Then Return
        Dim problem As String = Nothing
        Dim unreadable As String = Nothing
        Dim ini = TcIni.Load(file, problem, unreadable)
        If ini Is Nothing Then
            _set.NotRead.Add(NotReadLine(UserCommandsFile, unreadable, "tc.bars.notRead.notSettings"))
            Return
        End If
        For Each name In ini.SectionNames
            If Not name.StartsWith("em_", StringComparison.OrdinalIgnoreCase) Then Continue For
            Dim values As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
            For Each p In ini.Lines(name)
                values(p.Key) = p.Value
            Next
            _tcCommands(name) = values
        Next
        For Each pair In _tcCommands
            Dim cmd = Value(pair.Value, "cmd")
            ' Bar switches and Total Commander's own commands are not user commands: buttons naming them
            ' become sub-bars or actions.
            If OpenBarTarget(cmd) IsNot Nothing OrElse cmd.StartsWith("cm_", StringComparison.OrdinalIgnoreCase) Then Continue For
            Dim admin = cmd.StartsWith("*", StringComparison.Ordinal)
            If admin Then cmd = cmd.Substring(1).Trim()
            Dim extra As String = Nothing
            Dim rawProgram = SplitCommand(cmd, extra)
            Dim program = ExpandProgram(rawProgram)
            If String.IsNullOrWhiteSpace(program) Then
                _set.Dropped.Add(pair.Key & " - runs nothing")
                Continue For
            End If
            Dim params = Value(pair.Value, "param")
            If extra IsNot Nothing Then params = (extra & " " & params).Trim()
            If BarSecrets.HasPassword(params, program) Then
                _set.Dropped.Add(pair.Key & " - holds a password")
                Continue For
            End If
            Dim caption = Value(pair.Value, "menu")
            Dim ucmd As New UserCommand() With {
                .Id = pair.Key, .Name = If(caption.Length > 0, caption, pair.Key),
                .Program = program, .Parameters = params,
                .WorkingFolder = Expand(Value(pair.Value, "path")), .RunAsAdmin = admin}
            _set.UserCommands.Add(ucmd)
            _set.Applications.Add(ClassifyApplication(ucmd.Name, cmd, program, params, ucmd.WorkingFolder, admin))
        Next
    End Sub

    Private Shared Function Value(values As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        Return If(values.TryGetValue(key, v), v.Trim(), "")
    End Function

    ' The bar file a command opens ("openbar <file>", a ".bar" file, or a user command that does either),
    ' or Nothing.
    Private Function OpenBarTarget(command As String, Optional depth As Integer = 0) As String
        Dim c = If(command, "").Trim()
        If c.StartsWith("openbar", StringComparison.OrdinalIgnoreCase) Then Return Expand(c.Substring(7).Trim())
        Dim values As Dictionary(Of String, String) = Nothing
        If depth = 0 AndAlso c.StartsWith("em_", StringComparison.OrdinalIgnoreCase) AndAlso _tcCommands.TryGetValue(c, values) Then
            Return OpenBarTarget(Value(values, "cmd"), 1)
        End If
        If c.TrimEnd(""""c).EndsWith(".bar", StringComparison.OrdinalIgnoreCase) Then Return Expand(c)
        Return Nothing
    End Function

    Private Function Expand(value As String) As String
        Dim v = If(value, "").Trim().Trim(""""c)
        If v.Length = 0 Then Return ""
        v = BuildVariable(v)
        Return TcReader.ExpandCommanderPath(v, _folder)
    End Function

    ' Total Commander builds start it with folder variables of their own (%P% for the programs folder and
    ' the like) that are set nowhere this reader can see. "%X%\rest" with X unknown to Windows: X is taken
    ' as the sub-folder of the Total Commander folder (one level down) that holds "rest"; once found, X
    ' stands for that folder for the rest of the read.
    Private ReadOnly _variables As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)

    Private Function BuildVariable(v As String) As String
        Dim m = Text.RegularExpressions.Regex.Match(v, "^%(\w+)%\\(.+)$")
        If Not m.Success Then Return v
        Dim name = m.Groups(1).Value
        If name.Equals("COMMANDER_PATH", StringComparison.OrdinalIgnoreCase) OrElse Environment.GetEnvironmentVariable(name) IsNot Nothing Then Return v
        Dim rest = m.Groups(2).Value
        Dim known As String = Nothing
        If _variables.TryGetValue(name, known) Then Return Path.Combine(known, rest)
        Dim firstPart = rest.Split(" "c)(0)
        Try
            For Each folder In Directory.GetDirectories(_folder)
                If IO.File.Exists(Path.Combine(folder, rest)) OrElse IO.File.Exists(Path.Combine(folder, firstPart)) OrElse
                   Directory.Exists(Path.Combine(folder, rest)) Then
                    _variables(name) = folder
                    Return Path.Combine(folder, rest)
                End If
            Next
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is ArgumentException
        End Try
        Return v
    End Function

    ' A program as written: a bare name stays bare (found on the PATH when run), anything else is expanded.
    Private Function ExpandProgram(value As String) As String
        Dim v = If(value, "").Trim().Trim(""""c)
        If v.IndexOfAny({"\"c, "/"c, "%"c}) < 0 Then Return v
        Return Expand(v)
    End Function

    ' ---- bars -------------------------------------------------------------------------------------

    Private Sub AddBar(file As String, defaultName As String, place As BarPlace, slot As Integer, fileName As String, caption As String)
        Dim full = If(String.IsNullOrWhiteSpace(file), If(defaultName Is Nothing, Nothing, Path.Combine(_folder, defaultName)), Expand(file))
        If full Is Nothing OrElse (String.IsNullOrWhiteSpace(file) AndAlso Not IO.File.Exists(full)) Then Return
        _placed.Add(SafeFull(full))
        Dim items = ReadBarFile(full, 0, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
        If items Is Nothing Then Return
        Dim bar As New CommandBar() With {.FileName = fileName, .Place = place, .Slot = slot,
            .Caption = If(caption, Path.GetFileNameWithoutExtension(full))}
        bar.Items.AddRange(items)
        _set.Bars.Add(bar)
    End Sub

    ' Alt+6's bar: a sub-bar of a category bar that already holds it stays there; otherwise it hangs
    ' at the end of the last category bar read.
    Private Sub HangAlternative(file As String)
        Dim name = Path.GetFileNameWithoutExtension(Expand(file))
        If Not _placed.Add(SafeFull(Expand(file))) OrElse _set.Bars.Any(Function(b) Holds(b.Items, name)) Then Return
        Dim last = _set.Bars.Where(Function(b) b.Place = BarPlace.Category).OrderBy(Function(b) b.Slot).LastOrDefault()
        If last Is Nothing Then Return
        Dim items = ReadBarFile(Expand(file), 1, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
        If items Is Nothing Then Return
        Dim sub_ As New BarItem() With {.Type = BarItemType.SubBar, .Caption = name}
        sub_.Items.AddRange(items)
        last.Items.Add(sub_)
        _subBars(SafeFull(Expand(file))) = sub_
        _set.SubBars += 1
    End Sub

    ' A key that opens a bar in Total Commander (Alt+6, the web links, the bar menu) is the key of that
    ' bar's sub-bar; a bar no button leads to hangs at the end of the last category bar (FILEDO-0437).
    Private Sub KeyBars(shortcuts As List(Of KeyValuePair(Of String, String)))
        For Each p In shortcuts
            Dim target = OpenBarTarget(p.Value.Trim())
            Dim chord = KeyChord.Canonical(TcKeys.ChordText(p.Key, False))
            If target Is Nothing OrElse chord Is Nothing Then Continue For
            Dim full = SafeFull(target)
            If Not _subBars.ContainsKey(full) Then HangAlternative(target)
            Dim sub_ As BarItem = Nothing
            If _subBars.TryGetValue(full, sub_) AndAlso String.IsNullOrEmpty(sub_.Key) Then sub_.Key = chord
        Next
    End Sub

    Private Shared Function Holds(items As IEnumerable(Of BarItem), name As String) As Boolean
        Return items.Any(Function(i) i.Type = BarItemType.SubBar AndAlso
            (String.Equals(i.Caption, name, StringComparison.OrdinalIgnoreCase) OrElse Holds(i.Items, name)))
    End Function

    ' One "not read" line in the window's language: the file's name and the reason. A file that could not be
    ' read at all names the failure (unreadable is its exception name); otherwise the reason key says what it is.
    Private Shared Function NotReadLine(name As String, unreadable As String, reasonKey As String) As String
        Dim culture = Globalization.CultureInfo.CurrentCulture
        If unreadable IsNot Nothing Then Return String.Format(culture, CommanderText.T("tc.bars.notRead.unreadable"), name, unreadable)
        Return String.Format(culture, CommanderText.T(reasonKey), name)
    End Function

    ' A .bar file's items, or Nothing (with a "not read" line) when it cannot be read.
    Private Function ReadBarFile(file As String, depth As Integer, open As HashSet(Of String)) As List(Of BarItem)
        Dim shown = Path.GetFileName(file)
        If depth > MaxDepth OrElse open.Contains(file) Then
            _set.NotRead.Add(shown & " - opens itself again")
            Return Nothing
        End If
        Dim problem As String = Nothing
        Dim unreadable As String = Nothing
        Dim ini = If(IO.File.Exists(file), TcIni.Load(file, problem, unreadable), Nothing)
        If ini Is Nothing OrElse Not ini.HasSection("Buttonbar") Then
            If IO.File.Exists(file) Then
                _set.NotRead.Add(NotReadLine(shown, unreadable, "tc.bars.notRead.notBar"))
            Else
                _set.NotRead.Add(NotReadLine(shown, Nothing, "tc.bars.notRead.notThere"))
            End If
            Return Nothing
        End If
        open.Add(file)
        Dim values As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        For Each p In ini.Lines("Buttonbar")
            values(p.Key) = p.Value
        Next
        Dim count = 0
        Integer.TryParse(Value(values, "Buttoncount"), count)
        Dim items As New List(Of BarItem)()
        For i = 1 To Math.Min(count, 500)
            Dim item = ReadButton(values, i.ToString(Globalization.CultureInfo.InvariantCulture), depth, open)
            If item IsNot Nothing Then items.Add(item)
        Next
        open.Remove(file)
        Return items
    End Function

    Private Function ExpandIconSpec(rawIcon As String) As String
        Dim trimmed = If(rawIcon, "").Trim()
        If trimmed.Length = 0 Then Return ""
        Dim comma = trimmed.LastIndexOf(","c)
        Dim pathPart = trimmed
        Dim indexSuffix = ""
        If comma > 0 Then
            Dim rawIdx = trimmed.Substring(comma + 1).Trim()
            Dim idx As Integer
            If Integer.TryParse(rawIdx, Globalization.NumberStyles.Integer, Globalization.CultureInfo.InvariantCulture, idx) Then
                pathPart = trimmed.Substring(0, comma).Trim()
                indexSuffix = "," & idx.ToString(Globalization.CultureInfo.InvariantCulture)
            End If
        End If
        Dim expanded = Expand(pathPart)
        Dim bare = pathPart.Trim(""""c)
        If bare.IndexOfAny({"\"c, "/"c}) < 0 AndAlso Not bare.StartsWith("%", StringComparison.Ordinal) AndAlso
           Not IO.File.Exists(expanded) Then
            Dim sysCandidate = Path.Combine(Environment.SystemDirectory, bare)
            If IO.File.Exists(sysCandidate) Then expanded = sysCandidate
        End If
        Return expanded & indexSuffix
    End Function

    Private Function ReadButton(values As Dictionary(Of String, String), n As String, depth As Integer, open As HashSet(Of String)) As BarItem
        Dim icon = Value(values, "button" & n)
        Dim cmd = Value(values, "cmd" & n)
        Dim tip = Value(values, "menu" & n)
        If cmd.Length = 0 AndAlso icon.Length = 0 Then
            _set.Separators += 1
            Return BarItem.Separator()
        End If
        Dim iconFile = ExpandIconSpec(icon)
        Dim admin = cmd.StartsWith("*", StringComparison.Ordinal)
        If admin Then cmd = cmd.Substring(1).Trim()
        If cmd.Length = 0 Then
            _set.Dropped.Add(If(tip.Length > 0, tip, "button" & n) & " - runs nothing")
            Return Nothing
        End If

        Dim barFile = OpenBarTarget(cmd)
        If barFile IsNot Nothing Then
            ' A bar is laid out once: a button that switches to a bar already read (a "back" button, bars
            ' that point at each other) is a switch, not another copy of the bar.
            If Not _placed.Add(SafeFull(barFile)) Then
                _set.Links += 1
                Return Nothing
            End If
            Dim items = ReadBarFile(barFile, depth + 1, open)
            If items Is Nothing Then Return Nothing
            Dim sub_ As New BarItem() With {.Type = BarItemType.SubBar, .Icon = iconFile,
                .Caption = If(tip.Length > 0, tip, Path.GetFileNameWithoutExtension(barFile))}
            sub_.Items.AddRange(items)
            _subBars(SafeFull(barFile)) = sub_
            _set.SubBars += 1
            Return sub_
        End If

        Dim item As BarItem
        If cmd.StartsWith("cm_", StringComparison.OrdinalIgnoreCase) OrElse
           (cmd.StartsWith("em_", StringComparison.OrdinalIgnoreCase) AndAlso _tcCommands.ContainsKey(cmd) AndAlso
            Value(_tcCommands(cmd), "cmd").StartsWith("cm_", StringComparison.OrdinalIgnoreCase)) Then
            Dim isUserInternal = cmd.StartsWith("em_", StringComparison.OrdinalIgnoreCase)
            Dim internal = If(isUserInternal, Value(_tcCommands(cmd), "cmd"), cmd)
            Dim buttonParam = Value(values, "param" & n)
            Dim internalParam = If(isUserInternal, Value(_tcCommands(cmd), "param"), "")
            Dim combinedParam = (internalParam & " " & buttonParam).Trim()
            Dim action = TcKeys.ActionOf(internal, combinedParam)
            If action Is Nothing Then
                _set.Dropped.Add(If(tip.Length > 0, tip, cmd) & " - Commander has no such command")
                Return Nothing
            End If
            item = BarItem.Button(ButtonKind.Action, action, caption:=tip)
        ElseIf cmd.StartsWith("em_", StringComparison.OrdinalIgnoreCase) Then
            If Not _set.UserCommands.Any(Function(c) String.Equals(c.Id, cmd, StringComparison.OrdinalIgnoreCase)) Then
                _set.Dropped.Add(If(tip.Length > 0, tip, cmd) & " - no such user command")
                Return Nothing
            End If
            item = BarItem.Button(ButtonKind.UserCommand, cmd, caption:=tip)
        ElseIf String.Equals(cmd, "cd", StringComparison.OrdinalIgnoreCase) OrElse cmd.StartsWith("cd ", StringComparison.OrdinalIgnoreCase) Then
            Dim folder = If(cmd.Length <= 3, "", Expand(cmd.Substring(3)))
            If folder.Length = 0 Then
                _set.Dropped.Add(If(tip.Length > 0, tip, "button" & n) & " - runs nothing")
                Return Nothing
            End If
            item = BarItem.Button(ButtonKind.Folder, folder, caption:=tip)
        Else
            Dim extra As String = Nothing
            Dim program = ExpandProgram(SplitCommand(cmd, extra))
            If String.IsNullOrWhiteSpace(program) Then
                _set.Dropped.Add(If(tip.Length > 0, tip, "button" & n) & " - runs nothing")
                Return Nothing
            End If
            Dim params = Value(values, "param" & n)
            If extra IsNot Nothing Then params = (extra & " " & params).Trim()
            If BarSecrets.HasPassword(params, program) Then
                _set.Dropped.Add(If(tip.Length > 0, tip, Path.GetFileName(program)) & " - holds a password")
                Return Nothing
            End If
            item = BarItem.Button(ButtonKind.Program, program, caption:=tip, parameters:=params)
            item.Run.WorkingFolder = Expand(Value(values, "path" & n))
            Dim exe = Path.GetFileName(program)
            If tip.Length = 0 OrElse String.Equals(tip, exe, StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(tip, Path.GetFileNameWithoutExtension(exe), StringComparison.OrdinalIgnoreCase) Then _set.OwnButtons += 1
            OfferSwap(item, program)
            Dim app = ClassifyApplication(If(tip.Length > 0, tip, exe), cmd, program, params, item.Run.WorkingFolder, admin)
            _set.Applications.Add(app)
            If app.Status = TcAppStatus.Missing Then _missing.Add(program)
        End If
        item.Run.RunAsAdmin = admin
        item.Icon = iconFile
        _set.Buttons += 1
        Return item
    End Function

    Private Sub OfferSwap(item As BarItem, program As String)
        Dim exe = Path.GetFileName(program)
        Dim inUse As String = Nothing
        If _inUse.TryGetValue(exe, inUse) Then
            If Not String.Equals(Path.GetFullPath(inUse), SafeFull(program), StringComparison.OrdinalIgnoreCase) Then
                _set.Swaps.Add(New TcSwap() With {.Kind = TcSwapKind.StaleCopy, .Item = item, .FromProgram = program,
                                                  .ToKind = ButtonKind.Program, .ToTarget = inUse})
            End If
            Return
        End If
        Dim lower = exe.ToLowerInvariant()
        For Each entry In SwapTable
            If lower.Contains(entry.Part) Then
                _set.Swaps.Add(New TcSwap() With {.Kind = TcSwapKind.FileDoDoesIt, .Item = item, .FromProgram = program,
                                                  .ToKind = ButtonKind.FileDo, .ToTarget = entry.Command})
                Return
            End If
        Next
    End Sub

    Private Function ClassifyApplication(label As String, rawCmd As String, program As String, params As String,
                                         workingFolder As String, admin As Boolean) As TcAppCommand
        Dim app As New TcAppCommand() With {
            .SourceLabel = label, .Program = program, .Parameters = params,
            .WorkingFolder = workingFolder, .RunAsAdmin = admin}
        Dim trimmed = If(rawCmd, "").Trim()
        If trimmed.StartsWith("""", StringComparison.Ordinal) AndAlso trimmed.IndexOf(""""c, 1) < 0 Then
            app.Status = TcAppStatus.Unresolved
            app.Reason = "unclosed quote"
            Return app
        End If
        If String.IsNullOrWhiteSpace(program) Then
            app.Status = TcAppStatus.Unresolved
            app.Reason = "empty command"
            Return app
        End If
        If HasUnexpandedVar(program) Then
            app.Status = TcAppStatus.Unresolved
            app.Reason = "unexpanded variable"
            Return app
        End If
        Dim resolved = ProgramLocator.Find(program, workingFolder)
        If resolved Is Nothing AndAlso _exists(program) Then resolved = program
        If resolved IsNot Nothing Then
            app.Status = If(admin, TcAppStatus.ElevationRequired, TcAppStatus.Available)
            app.ResolvedPath = resolved
        Else
            app.Status = TcAppStatus.Missing
            app.Reason = "not found"
        End If
        Return app
    End Function

    Private Shared Function HasUnexpandedVar(value As String) As Boolean
        Dim first = value.IndexOf("%"c)
        If first < 0 Then Return False
        Return value.IndexOf("%"c, first + 1) > first + 1
    End Function

    ' Unwraps Windows INI outer-quote wrapping (for example ""%P%\app.exe"" -> "%P%\app.exe").
    Private Shared Function UnwrapIniQuotes(value As String) As String
        Dim c = If(value, "").Trim()
        While c.Length >= 3 AndAlso c.StartsWith("""""", StringComparison.Ordinal) AndAlso c.EndsWith("""", StringComparison.Ordinal)
            c = c.Substring(1, c.Length - 2).Trim()
        End While
        If c = """""" Then Return ""
        Return c
    End Function

    ' A command field may carry arguments after the program: a quoted program ends at its closing quote;
    ' else the program ends after the first word ending in a program extension or a lone %VARIABLE%.
    ' extra = the arguments, or Nothing.
    Private Shared Function SplitCommand(cmd As String, ByRef extra As String) As String
        extra = Nothing
        Dim c = UnwrapIniQuotes(cmd)
        If c.Length = 0 Then Return ""
        If c.StartsWith("""""", StringComparison.Ordinal) Then
            Dim close2 = c.IndexOf("""""", 2, StringComparison.Ordinal)
            If close2 > 2 Then
                Dim rest2 = c.Substring(close2 + 2).Trim()
                If rest2.Length > 0 Then extra = rest2
                Return c.Substring(2, close2 - 2)
            End If
        End If
        If c.StartsWith("""", StringComparison.Ordinal) Then
            Dim close = c.IndexOf(""""c, 1)
            If close < 0 Then Return c.Trim(""""c)
            Dim rest = c.Substring(close + 1).Trim()
            If rest.Length > 0 Then extra = rest
            Return c.Substring(1, close - 1)
        End If
        Dim m = Text.RegularExpressions.Regex.Match(c, "^(%\w+%|.*?\.(exe|com|bat|cmd))(\s+)(.+)$", Text.RegularExpressions.RegexOptions.IgnoreCase)
        If Not m.Success Then Return c
        extra = m.Groups(4).Value.Trim()
        Return m.Groups(1).Value
    End Function

    Private Shared Function SafeFull(p As String) As String
        Try
            Return Path.GetFullPath(p)
        Catch
            Return p
        End Try
    End Function
End Class

' "Take in": the bars and user commands read, with the chosen swaps, put in place through the bar
' library; the part they replace is kept first so Undo puts it back.
Public NotInheritable Class TcBarTakeIn

    Public Const UndoFileName As String = "tc-bars-undo.json"
    Private Const UndoMetaKey As String = "_tcUndo"

    ' takeBars: the bars to take (their file names); Nothing = all. Nothing on success, else the reason
    ' (nothing is written then).
    Public Shared Function Apply(library As BarLibrary, read As TcBarSet, Optional takeBars As ICollection(Of String) = Nothing,
                                 Optional takeCommands As Boolean = True, Optional undoFileName As String = UndoFileName) As String
        library.Load()
        Dim before = library.ExportPart()
        Dim userCommandsFile = Path.Combine(library.Folder, BarLibrary.UserCommandsFileName)
        Dim hadUserCommandsFile = File.Exists(userCommandsFile)
        Dim incomingBars = read.Bars.Where(Function(b) takeBars Is Nothing OrElse takeBars.Contains(b.FileName)).ToList()
        Dim incomingCommands = If(takeCommands, read.UserCommands.ToList(), New List(Of UserCommand)())
        Dim savedRuns As New List(Of (Run As ButtonRun, Kind As ButtonKind, Target As String, Parameters As String, WorkingFolder As String))()
        Dim undoPath = Path.Combine(library.Folder, undoFileName)
        Dim hadUndoFile = File.Exists(undoPath)
        Dim previousUndoBytes As Byte() = Nothing
        If hadUndoFile Then
            Try
                previousUndoBytes = File.ReadAllBytes(undoPath)
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.undoFail"), ex.GetType().Name)
            End Try
        End If
        Try
            For Each s In read.Swaps.Where(Function(x) x.Chosen AndAlso incomingBars.Any(Function(b) ContainsItem(b.Items, x.Item)))
                Dim run = s.Item.Run
                savedRuns.Add((run, run.Kind, run.Target, run.Parameters, run.WorkingFolder))
                run.Kind = s.ToKind
                run.Target = s.ToTarget
                If s.Kind = TcSwapKind.FileDoDoesIt Then
                    run.Parameters = ""
                    run.WorkingFolder = ""
                End If
            Next
            Dim incoming As New BarLibrary(library.Folder)
            incoming.Bars.AddRange(incomingBars)
            incoming.UserCommands.AddRange(incomingCommands)
            before(UndoMetaKey) = New JsonObject From {
                {"bars", incomingBars.Count > 0},
                {"commands", incomingCommands.Count > 0},
                {"hadUserCommandsFile", hadUserCommandsFile}}
            Dim partToImport = incoming.ExportPart()
            Try
                SettingsStore.WriteAtomic(undoPath, Text.Encoding.UTF8.GetBytes(before.ToJsonString()))
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                Return String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.undoFail"), ex.GetType().Name)
            End Try
            Dim problem = library.ImportPart(partToImport, replace:=False)
            If problem IsNot Nothing Then
                RestoreUndoFile(undoPath, hadUndoFile, previousUndoBytes)
                Return problem.Message()
            End If
            If Not hadUserCommandsFile AndAlso Not takeCommands AndAlso library.UserCommands.Count = 0 Then
                TryDeleteFile(userCommandsFile)
            End If
            Return Nothing
        Finally
            ' Keep the caller's parsed TcBarSet unchanged across retries and previews.
            For Each saved In savedRuns
                saved.Run.Kind = saved.Kind
                saved.Run.Target = saved.Target
                saved.Run.Parameters = saved.Parameters
                saved.Run.WorkingFolder = saved.WorkingFolder
            Next
        End Try
    End Function

    Public Shared Function CanUndo(library As BarLibrary, Optional undoFileName As String = UndoFileName) As Boolean
        Return File.Exists(Path.Combine(library.Folder, undoFileName))
    End Function

    ' Puts back the bars and user commands the last take-in replaced. False when there is nothing to undo
    ' or it cannot be put back.
    Public Shared Function Undo(library As BarLibrary, Optional undoFileName As String = UndoFileName) As Boolean
        Dim file = Path.Combine(library.Folder, undoFileName)
        If Not IO.File.Exists(file) Then Return False
        Dim undoObj As JsonObject
        Try
            undoObj = TryCast(JsonNode.Parse(IO.File.ReadAllText(file)), JsonObject)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is JsonException
            Return False
        End Try
        If undoObj Is Nothing Then Return False
        Dim restoreBars = True
        Dim restoreCommands = True
        Dim hadUserCommandsFile = True
        Dim meta = TryCast(undoObj(UndoMetaKey), JsonObject)
        If meta IsNot Nothing Then
            restoreBars = ReadMetaFlag(meta, "bars", True)
            restoreCommands = ReadMetaFlag(meta, "commands", True)
            hadUserCommandsFile = ReadMetaFlag(meta, "hadUserCommandsFile", True)
            undoObj.Remove(UndoMetaKey)
        End If
        Dim userCommandsFile = Path.Combine(library.Folder, BarLibrary.UserCommandsFileName)
        If Not restoreBars AndAlso Not restoreCommands Then
            library.Load()
            If Not hadUserCommandsFile AndAlso library.UserCommands.Count = 0 Then TryDeleteFile(userCommandsFile)
            IO.File.Delete(file)
            Return True
        End If
        If restoreBars AndAlso Not restoreCommands Then
            library.Load()
            Dim current = library.ExportPart()
            undoObj("userCommands") = current("userCommands")?.DeepClone()
            MergeChains(undoObj, current)
        ElseIf Not restoreBars AndAlso restoreCommands Then
            library.Load()
            Dim current = library.ExportPart()
            undoObj("bars") = current("bars")?.DeepClone()
            undoObj("chains") = current("chains")?.DeepClone()
        End If
        If library.ImportPart(undoObj, replace:=True) IsNot Nothing Then Return False
        If Not hadUserCommandsFile AndAlso library.UserCommands.Count = 0 Then TryDeleteFile(userCommandsFile)
        IO.File.Delete(file)
        Return True
    End Function

    Private Shared Function ContainsItem(items As IEnumerable(Of BarItem), target As BarItem) As Boolean
        If target Is Nothing Then Return False
        For Each item In items
            If item Is target Then Return True
            If item.Type = BarItemType.SubBar AndAlso ContainsItem(item.Items, target) Then Return True
        Next
        Return False
    End Function

    Private Shared Function ReadMetaFlag(meta As JsonObject, key As String, fallback As Boolean) As Boolean
        Dim v As Boolean
        Dim node = TryCast(meta(key), JsonValue)
        Return If(node IsNot Nothing AndAlso node.TryGetValue(v), v, fallback)
    End Function

    Private Shared Sub MergeChains(target As JsonObject, source As JsonObject)
        Dim srcChains = TryCast(source("chains"), JsonObject)
        If srcChains Is Nothing Then Return
        Dim dstChains = TryCast(target("chains"), JsonObject)
        If dstChains Is Nothing Then
            dstChains = New JsonObject()
            target("chains") = dstChains
        End If
        For Each pair In srcChains
            If Not dstChains.ContainsKey(pair.Key) AndAlso pair.Value IsNot Nothing Then
                dstChains(pair.Key) = pair.Value.DeepClone()
            End If
        Next
    End Sub

    Private Shared Sub RestoreUndoFile(undoPath As String, hadUndoFile As Boolean, previousUndoBytes As Byte())
        Try
            If hadUndoFile AndAlso previousUndoBytes IsNot Nothing Then
                SettingsStore.WriteAtomic(undoPath, previousUndoBytes)
            Else
                TryDeleteFile(undoPath)
            End If
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            CommanderAppData.LogSaveFailure("TcBars.RestoreUndo", undoPath, ex)
        End Try
    End Sub

    Private Shared Sub TryDeleteFile(filePath As String)
        Try
            If IO.File.Exists(filePath) Then IO.File.Delete(filePath)
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
    End Sub
End Class
