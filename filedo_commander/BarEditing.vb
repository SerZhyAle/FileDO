Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Input

' Editing the bars (FILEDO-0431): what a dropped file or command becomes, which keys a button may take,
' where the run-mode row is offered, moving and removing buttons, and what a Queue button hands to the
' job host. No window here; CommanderWindow.BarEdit.vb draws and saves.
' Where a dragged button or dropped item lands on a bar (FILEDO-1622).
Public NotInheritable Class BarDropSlot
    Public Property InsertIndex As Integer
    Public Property OnEdge As Boolean
    Public Property OnButton As Boolean
    Public Property MarkerAxis As Double
    Public Property CrossStart As Double
    Public Property CrossEnd As Double
End Class

Public Module BarEdits

    Private ReadOnly ProgramEndings As String() = {".exe", ".com", ".cmd", ".bat", ".ps1", ".vbs", ".js", ".lnk", ".msc", ".py", ".appref-ms"}

    ' A dropped path as a button: a folder opens, a .lnk shortcut resolves its target, arguments, working
    ' folder and icon (falling back cleanly when unresolvable), a program or script runs, any other file
    ' opens with its program. The caption is the name; the icon comes from the file itself.
    Public Function ButtonFromPath(path As String) As BarItem
        If String.IsNullOrWhiteSpace(path) Then Return Nothing
        Dim clean = path.Trim().Trim(""""c).TrimEnd("\"c)
        If clean.Length = 2 AndAlso clean(1) = ":"c Then clean &= "\"
        If Directory.Exists(clean) Then
            Dim name = IO.Path.GetFileName(clean)
            Return BarItem.Button(ButtonKind.Folder, clean, caption:=If(name.Length = 0, clean, name))
        End If
        If IO.Path.GetExtension(clean).Equals(".lnk", StringComparison.OrdinalIgnoreCase) AndAlso File.Exists(clean) Then
            Dim info = ShellShortcut.ReadDetails(clean)
            If info IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(info.Target) Then
                Dim target = info.Target.Trim().Trim(""""c)
                Dim caption = IO.Path.GetFileNameWithoutExtension(clean)
                If String.IsNullOrEmpty(caption) Then caption = IO.Path.GetFileNameWithoutExtension(target)
                Dim args = If(info.Arguments, "").Trim()
                If BarSecrets.HasPassword(args, target) Then args = ""
                Dim workDir = If(info.WorkingFolder, "").Trim().Trim(""""c)
                Dim iconPath = If(info.IconLocation, "").Trim().Trim(""""c)
                If iconPath.Length > 0 AndAlso Not File.Exists(Environment.ExpandEnvironmentVariables(iconPath)) Then iconPath = ""
                If iconPath.Length = 0 Then iconPath = If(File.Exists(Environment.ExpandEnvironmentVariables(target)), target, clean)
                Dim resolved = BarItem.Button(ButtonKind.Program, target, caption:=caption, parameters:=args)
                resolved.Run.WorkingFolder = workDir
                resolved.Icon = iconPath
                Return resolved
            End If
        End If
        Dim item = BarItem.Button(ButtonKind.Program, clean, caption:=IO.Path.GetFileNameWithoutExtension(clean))
        item.Icon = clean
        Return item
    End Function

    Public Function IsBarFile(path As String) As Boolean
        Return Not String.IsNullOrWhiteSpace(path) AndAlso
               IO.Path.GetExtension(path.Trim().Trim(""""c)).Equals(".bar", StringComparison.OrdinalIgnoreCase)
    End Function

    ' Deep copy of a bar item for in-place Duplicate; clears Key to avoid hotkey clashes.
    Public Function CloneItem(item As BarItem) As BarItem
        If item Is Nothing Then Return Nothing
        Dim copy As New BarItem() With {
            .Type = item.Type,
            .Caption = item.Caption,
            .TextKey = item.TextKey,
            .Icon = item.Icon,
            .Key = "",
            .Run = CloneRun(item.Run),
            .ShiftClick = CloneRun(item.ShiftClick),
            .CtrlClick = CloneRun(item.CtrlClick)}
        For Each child In item.Items
            Dim childCopy = CloneItem(child)
            If childCopy IsNot Nothing Then copy.Items.Add(childCopy)
        Next
        Return copy
    End Function

    Private Function CloneRun(run As ButtonRun) As ButtonRun
        If run Is Nothing Then Return Nothing
        Return New ButtonRun() With {
            .Kind = run.Kind,
            .Target = run.Target,
            .Parameters = run.Parameters,
            .WorkingFolder = run.WorkingFolder,
            .RunMode = run.RunMode,
            .Queue = run.Queue,
            .RunAsAdmin = run.RunAsAdmin}
    End Function

    ' True when dropped files should be inserted as buttons instead of running the button under the cursor.
    Public Function ShouldInsertDroppedFiles(files As IEnumerable(Of String), onButton As Boolean, onEdge As Boolean,
                                               shiftHeld As Boolean, buttonAcceptsFiles As Boolean) As Boolean
        If files Is Nothing OrElse Not onButton OrElse shiftHeld OrElse onEdge OrElse Not buttonAcceptsFiles Then Return True
        Return files.Any(Function(f) IsBarFile(f))
    End Function

    ' Computes the insertion slot and marker coordinates for a drag pointer over a bar panel.
    Public Function ResolveDropSlot(rects As IList(Of Tuple(Of Integer, Rect)), pt As Point, vertical As Boolean,
                                    totalCount As Integer, panelWidth As Double, panelHeight As Double) As BarDropSlot
        If rects Is Nothing OrElse rects.Count = 0 Then
            Dim crossEnd = Math.Max(22.0, If(vertical, panelWidth, panelHeight) - 2.0)
            Return New BarDropSlot() With {
                .InsertIndex = Math.Max(0, totalCount),
                .OnEdge = True,
                .OnButton = False,
                .MarkerAxis = 2.0,
                .CrossStart = 2.0,
                .CrossEnd = crossEnd}
        End If
        For Each entry In rects
            Dim idx = entry.Item1
            Dim r = entry.Item2
            If pt.X >= r.Left AndAlso pt.X <= r.Right AndAlso pt.Y >= r.Top AndAlso pt.Y <= r.Bottom Then
                If vertical Then
                    Dim edge = Math.Max(6.0, Math.Min(r.Height * 0.25, 14.0))
                    Dim topEdge = pt.Y <= r.Top + edge
                    Dim bottomEdge = pt.Y >= r.Bottom - edge
                    Dim beforeHalf = pt.Y < r.Top + r.Height / 2.0
                    Dim onEdge = topEdge OrElse bottomEdge
                    Dim useBefore = If(onEdge, topEdge, beforeHalf)
                    Return New BarDropSlot() With {
                        .InsertIndex = If(useBefore, idx, idx + 1),
                        .OnEdge = onEdge,
                        .OnButton = True,
                        .MarkerAxis = If(useBefore, Math.Max(1.0, r.Top - 1.0), r.Bottom + 1.0),
                        .CrossStart = r.Left,
                        .CrossEnd = r.Right}
                Else
                    Dim edge = Math.Max(6.0, Math.Min(r.Width * 0.25, 14.0))
                    Dim leftEdge = pt.X <= r.Left + edge
                    Dim rightEdge = pt.X >= r.Right - edge
                    Dim beforeHalf = pt.X < r.Left + r.Width / 2.0
                    Dim onEdge = leftEdge OrElse rightEdge
                    Dim useBefore = If(onEdge, leftEdge, beforeHalf)
                    Return New BarDropSlot() With {
                        .InsertIndex = If(useBefore, idx, idx + 1),
                        .OnEdge = onEdge,
                        .OnButton = True,
                        .MarkerAxis = If(useBefore, Math.Max(1.0, r.Left - 1.0), r.Right + 1.0),
                        .CrossStart = r.Top,
                        .CrossEnd = r.Bottom}
                End If
            End If
        Next
        Dim band = rects.Where(Function(e) If(vertical,
                                              pt.X >= e.Item2.Left - 4.0 AndAlso pt.X <= e.Item2.Right + 4.0,
                                              pt.Y >= e.Item2.Top - 4.0 AndAlso pt.Y <= e.Item2.Bottom + 4.0)).ToList()
        If band.Count = 0 Then
            Dim closest = rects.OrderBy(Function(e) If(vertical,
                                                       Math.Abs(pt.X - (e.Item2.Left + e.Item2.Width / 2.0)),
                                                       Math.Abs(pt.Y - (e.Item2.Top + e.Item2.Height / 2.0)))).First()
            Dim cr = closest.Item2
            band = rects.Where(Function(e) If(vertical,
                                              Math.Abs((e.Item2.Left + e.Item2.Width / 2.0) - (cr.Left + cr.Width / 2.0)) <= Math.Max(cr.Width, 8.0),
                                              Math.Abs((e.Item2.Top + e.Item2.Height / 2.0) - (cr.Top + cr.Height / 2.0)) <= Math.Max(cr.Height, 8.0))).ToList()
        End If
        Dim ordered = band.OrderBy(Function(e) If(vertical, e.Item2.Top, e.Item2.Left)).ToList()
        Dim afterEntry = ordered.FirstOrDefault(Function(e) If(vertical,
                                                               e.Item2.Top + e.Item2.Height / 2.0 > pt.Y,
                                                               e.Item2.Left + e.Item2.Width / 2.0 > pt.X))
        If afterEntry IsNot Nothing Then
            Dim ar = afterEntry.Item2
            Return New BarDropSlot() With {
                .InsertIndex = afterEntry.Item1,
                .OnEdge = True,
                .OnButton = False,
                .MarkerAxis = If(vertical, Math.Max(1.0, ar.Top - 1.0), Math.Max(1.0, ar.Left - 1.0)),
                .CrossStart = If(vertical, ar.Left, ar.Top),
                .CrossEnd = If(vertical, ar.Right, ar.Bottom)}
        End If
        Dim last = ordered(ordered.Count - 1)
        Dim lr = last.Item2
        Return New BarDropSlot() With {
            .InsertIndex = last.Item1 + 1,
            .OnEdge = True,
            .OnButton = False,
            .MarkerAxis = If(vertical, lr.Bottom + 1.0, lr.Right + 1.0),
            .CrossStart = If(vertical, lr.Left, lr.Top),
            .CrossEnd = If(vertical, lr.Right, lr.Bottom)}
    End Function

    ' A dropped text "filedo <command> [parameters]" (or a bare command id) as a FileDO button.
    Public Function ButtonFromText(text As String) As BarItem
        If String.IsNullOrWhiteSpace(text) Then Return Nothing
        Dim words = JobPlanner.SplitArgs(text.Trim())
        If words.Count > 0 AndAlso (words(0).Equals("filedo", StringComparison.OrdinalIgnoreCase) OrElse
                                    words(0).Equals("filedo.exe", StringComparison.OrdinalIgnoreCase)) Then words.RemoveAt(0)
        If words.Count = 0 OrElse words(0).StartsWith("-", StringComparison.Ordinal) Then Return Nothing
        If words(0).IndexOfAny(IO.Path.GetInvalidFileNameChars()) >= 0 Then Return Nothing
        Dim parameters = String.Join(" ", words.Skip(1).Select(Function(w) ArgQuoting.EscapeArg(w)))
        Return BarItem.Button(ButtonKind.FileDo, words(0), caption:=words(0), parameters:=parameters)
    End Function

    Public Function IsProgram(path As String) As Boolean
        Return ProgramEndings.Contains(IO.Path.GetExtension(If(path, "")).ToLowerInvariant())
    End Function

    ' The text key of the reason a key is refused for a button, or Nothing when it may be used ("" = no key).
    Public Function KeyRefusal(text As String) As String
        If String.IsNullOrWhiteSpace(text) Then Return Nothing
        Dim chord As KeyChord = Nothing
        If Not KeyChord.TryParse(text.Trim(), chord) Then Return "bars.refuse.notation"
        If StealsTyping(chord) Then Return "bars.refuse.typing"
        Return ChordRules.Refusal(chord)
    End Function

    ' A key the panels and the command line need for typing and editing text (ChordRules).
    Public Function StealsTyping(chord As KeyChord) As Boolean
        Return ChordRules.StealsTyping(chord)
    End Function

    ' Whether Start, Background and Queue are offered: only for what the job host runs - a FileDO command
    ' or chain, or an action that runs one or declares CanRunAsJob (FILEDO-0434). Window and screen actions,
    ' folders and immediate actions run at once.
    Public Function RunModeOffered(run As ButtonRun, Optional find As Func(Of String, CommanderAction) = Nothing) As Boolean
        If run Is Nothing Then Return False
        Select Case run.Kind
            Case ButtonKind.FileDo, ButtonKind.Chain
                Return True
            Case ButtonKind.Action
                Dim a = If(find Is Nothing, Nothing, find.Invoke(run.Target))
                Return a IsNot Nothing AndAlso (a.CanRunAsJob OrElse
                       ((a.Runs = ActionRuns.FileDoCommand OrElse a.Runs = ActionRuns.FileDoChain) AndAlso Not String.IsNullOrEmpty(a.Command)))
            Case ButtonKind.ProgramFunction
                Dim a = If(find Is Nothing, Nothing, find.Invoke(CommanderWindow.ProgramFunctionAction(run.Target)))
                Return a IsNot Nothing AndAlso a.CanRunAsJob
        End Select
        Return False
    End Function

    ' Moves the item at index by delta inside the list; False when it cannot move.
    Public Function MoveItem(items As List(Of BarItem), index As Integer, delta As Integer) As Boolean
        Dim target = index + delta
        If index < 0 OrElse index >= items.Count OrElse target < 0 OrElse target >= items.Count Then Return False
        Dim item = items(index)
        items.RemoveAt(index)
        items.Insert(target, item)
        Return True
    End Function

    ' The FileDO command of a Queue or Background button: its command and parameters, the selection as one
    ' --items-from list file when there is one, so one job and one undo carry it all.
    Public Function QueueCommand(run As ButtonRun, command As String, paths As IList(Of String), listFile As String) As List(Of String)
        Dim handed As New List(Of String)()
        handed.AddRange(JobPlanner.SplitArgs(command))
        If Not String.IsNullOrWhiteSpace(run.Parameters) Then handed.AddRange(JobPlanner.SplitArgs(run.Parameters))
        If paths IsNot Nothing AndAlso paths.Count > 0 Then
            JobPlanner.WriteList(listFile, paths)
            handed.Add("--items-from")
            handed.Add(listFile)
        End If
        Return handed
    End Function

    ' A program's argument line with the dropped files after its own parameters.
    Public Function WithFiles(parameters As String, files As IEnumerable(Of String)) As String
        Dim quoted = String.Join(" ", files.Select(Function(f) ArgQuoting.EscapeArg(f)))
        If String.IsNullOrWhiteSpace(parameters) Then Return quoted
        Return parameters.Trim() & " " & quoted
    End Function
End Module
