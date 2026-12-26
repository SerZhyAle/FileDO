Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Input

' Editing the bars (FILEDO-0431): what a dropped file or command becomes, which keys a button may take,
' where the run-mode row is offered, moving and removing buttons, and what a Queue button hands to the
' job host. No window here; CommanderWindow.BarEdit.vb draws and saves.
Public Module BarEdits

    Private ReadOnly ProgramEndings As String() = {".exe", ".com", ".cmd", ".bat", ".ps1", ".vbs", ".js", ".lnk", ".msc", ".py", ".appref-ms"}

    ' A dropped path as a button: a folder opens, a program or script runs, any other file opens with its
    ' program. The caption is the name; the icon comes from the file itself.
    Public Function ButtonFromPath(path As String) As BarItem
        If String.IsNullOrWhiteSpace(path) Then Return Nothing
        Dim clean = path.Trim().Trim(""""c).TrimEnd("\"c)
        If clean.Length = 2 AndAlso clean(1) = ":"c Then clean &= "\"
        If Directory.Exists(clean) Then
            Dim name = IO.Path.GetFileName(clean)
            Return BarItem.Button(ButtonKind.Folder, clean, caption:=If(name.Length = 0, clean, name))
        End If
        Dim item = BarItem.Button(ButtonKind.Program, clean, caption:=IO.Path.GetFileNameWithoutExtension(clean))
        item.Icon = clean
        Return item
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
