Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.IO
Imports System.Text.Json.Nodes

' The command line (FILEDO-0402): what a typed line is and how it runs in the current folder. A line
' that starts with "filedo" runs that FileDO command at once in a console that stays open, so its
' answer can be read; "cd <folder>", a drive ("D:") or a folder name changes the panel's folder; a web
' link opens in the browser; "cmd", "powershell" or "pwsh" opens a console in the folder; an existing
' file opens as Explorer opens it; anything else starts as a program, or through cmd when it is not
' one (a cmd command such as "dir").
Public Enum LineKind
    None
    ChangeFolder
    FileDo
    Url
    Console
    OpenFile
    Program
End Enum

Public NotInheritable Class LinePlan
    Public Property Kind As LineKind
    Public Property Target As String = ""
    Public Property Arguments As String = ""
End Class

Public NotInheritable Class CommandCompletion
    Public ReadOnly Line As String
    Public ReadOnly Start As Integer
    Public ReadOnly Length As Integer

    Friend Sub New(line As String, start As Integer, length As Integer)
        Me.Line = line
        Me.Start = start
        Me.Length = length
    End Sub
End Class

Public Module CommandLineRun

    Private ReadOnly Consoles As String() = {"cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe"}

    ' How long the folders of one completion may take to list their names; one that does not answer is left out.
    Friend Property ListWait As TimeSpan = TimeSpan.FromMilliseconds(1500)
    ' Test hook: replaces the listing of one folder (folder, programs only).
    Friend ListForTest As Func(Of String, Boolean, List(Of String)) = Nothing
    Private ReadOnly Listings As New Dictionary(Of String, Task(Of List(Of String)))(StringComparer.OrdinalIgnoreCase)

    ' The names in one folder, read on a worker thread. A listing that still runs is shared, so a dead
    ' network folder holds one thread however often the key is pressed.
    Private Function NamesIn(folder As String, programsOnly As Boolean) As Task(Of List(Of String))
        Dim key = If(programsOnly, "programs|", "all|") & folder
        SyncLock Listings
            Dim running As Task(Of List(Of String)) = Nothing
            If Listings.TryGetValue(key, running) AndAlso Not running.IsCompleted Then Return running
            For Each done In Listings.Where(Function(l) l.Value.IsCompleted).Select(Function(l) l.Key).ToList()
                Listings.Remove(done)
            Next
            running = Task.Run(Function() ReadNames(folder, programsOnly))
            Listings(key) = running
            Return running
        End SyncLock
    End Function

    Private Function ReadNames(folder As String, programsOnly As Boolean) As List(Of String)
        Dim hook = ListForTest
        If hook IsNot Nothing Then Return hook(folder, programsOnly)
        Dim names As New List(Of String)()
        Try
            If Not Directory.Exists(folder) Then Return names
            For Each entry In If(programsOnly, Directory.EnumerateFiles(folder, "*.exe"), Directory.EnumerateFileSystemEntries(folder))
                names.Add(Path.GetFileName(entry))
            Next
        Catch
        End Try
        Return names
    End Function

    ' Returns replacement text for the command token at the caret; it never classifies or starts a process.
    ' A token with a folder part ("sub\fi") takes the names of that folder and keeps the part as typed; the
    ' programs on PATH belong to the first word only (FILEDO-0920). Waits up to ListWait: call it off the window's thread.
    Public Function Complete(text As String, caret As Integer, folder As String) As List(Of CommandCompletion)
        Dim line = If(text, "")
        Dim position = Math.Max(0, Math.Min(caret, line.Length))
        Dim tokenStart = 0
        Dim quoted = False
        Dim i = 0
        While i < position
            If line(i) = """"c Then
                quoted = Not quoted
            ElseIf Char.IsWhiteSpace(line(i)) AndAlso Not quoted Then
                tokenStart = i + 1
            End If
            i += 1
        End While
        Dim tokenEnd = position
        quoted = False
        i = tokenStart
        While i < line.Length
            If line(i) = """"c Then
                quoted = Not quoted
            ElseIf Char.IsWhiteSpace(line(i)) AndAlso Not quoted Then
                Exit While
            End If
            tokenEnd = i + 1
            i += 1
        End While
        Dim raw = line.Substring(tokenStart, position - tokenStart)
        Dim typed = raw.Replace("""", "")
        ' A leading "/" is a program's switch, not a folder.
        Dim cut = If(typed.StartsWith("/"c), -1, typed.LastIndexOfAny({"\"c, "/"c}))
        Dim folderPart = typed.Substring(0, cut + 1)
        Dim prefix = typed.Substring(cut + 1)
        Dim listed As New List(Of Task(Of List(Of String)))()
        Dim source = If(folderPart.Length = 0, folder, Resolve(folder, folderPart))
        If Not String.IsNullOrEmpty(source) Then listed.Add(NamesIn(source, False))
        If folderPart.Length = 0 AndAlso String.IsNullOrWhiteSpace(line.Substring(0, tokenStart)) Then
            listed.AddRange(If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c).
                Select(Function(p) p.Trim().Trim(""""c)).
                Where(Function(p) p.Length > 0).
                Distinct(StringComparer.OrdinalIgnoreCase).
                Select(Function(p) NamesIn(p, True)))
        End If
        Try
            Task.WaitAll(listed.ToArray(), ListWait)
        Catch
        End Try
        Dim matches = listed.
            Where(Function(t) t.Status = TaskStatus.RanToCompletion).
            SelectMany(Function(t) t.Result).
            Where(Function(name) prefix.Length = 0 OrElse name.StartsWith(prefix, StringComparison.OrdinalIgnoreCase)).
            OrderBy(Function(name) name, StringComparer.OrdinalIgnoreCase).
            ThenBy(Function(name) name, StringComparer.Ordinal).
            Distinct(StringComparer.OrdinalIgnoreCase).
            Select(Function(name)
                       Dim full = folderPart & name
                       Dim replacement = If(full.Contains(" "c), """" & full & """", full)
                       Dim completed = line.Substring(0, tokenStart) & replacement & line.Substring(tokenEnd)
                       Return New CommandCompletion(completed, tokenStart + replacement.Length, replacement.Length)
                   End Function).ToList()
        Return matches
    End Function

    ' Splits "first rest": the first token may be quoted.
    Friend Function SplitFirst(text As String) As Tuple(Of String, String)
        Dim t = text.Trim()
        If t.StartsWith("""", StringComparison.Ordinal) Then
            Dim close = t.IndexOf(""""c, 1)
            If close > 0 Then Return Tuple.Create(t.Substring(1, close - 1), t.Substring(close + 1).Trim())
        End If
        Dim space = t.IndexOf(" "c)
        If space < 0 Then Return Tuple.Create(t, "")
        Return Tuple.Create(t.Substring(0, space), t.Substring(space + 1).Trim())
    End Function

    Private Function Resolve(folder As String, name As String) As String
        Try
            Dim expanded = Environment.ExpandEnvironmentVariables(name.Trim().Trim(""""c))
            If expanded.Length = 0 Then Return Nothing
            ' "\dir" starts at the root of the folder's drive, not of the drive Commander was started on.
            If (expanded(0) = "\"c OrElse expanded(0) = "/"c) AndAlso Not Path.IsPathFullyQualified(expanded) AndAlso
               Path.IsPathFullyQualified(If(folder, "")) Then Return Path.GetFullPath(expanded, folder)
            Return Path.GetFullPath(If(Path.IsPathRooted(expanded), expanded, Path.Combine(If(folder, ""), expanded)))
        Catch
            Return Nothing
        End Try
    End Function

    ' What a typed line is. Pure: it starts nothing; only folder and file existence is asked.
    Public Function Classify(text As String, folder As String) As LinePlan
        Dim t = If(text, "").Trim()
        If t.Length = 0 Then Return New LinePlan() With {.Kind = LineKind.None}
        Dim parts = SplitFirst(t)
        Dim first = parts.Item1
        Dim rest = parts.Item2
        Dim lower = first.ToLowerInvariant()
        If lower = "cd" OrElse lower = "chdir" Then
            Dim target = If(rest.Length = 0, Nothing, Resolve(folder, rest))
            Return If(target Is Nothing, New LinePlan() With {.Kind = LineKind.None},
                      New LinePlan() With {.Kind = LineKind.ChangeFolder, .Target = target})
        End If
        If t.Length = 2 AndAlso Char.IsLetter(t(0)) AndAlso t(1) = ":"c Then
            Return New LinePlan() With {.Kind = LineKind.ChangeFolder, .Target = Char.ToUpperInvariant(t(0)) & ":\"}
        End If
        If lower = "filedo" OrElse lower = "filedo.exe" Then Return New LinePlan() With {.Kind = LineKind.FileDo, .Arguments = rest}
        If lower.StartsWith("http://", StringComparison.Ordinal) OrElse lower.StartsWith("https://", StringComparison.Ordinal) Then
            Return New LinePlan() With {.Kind = LineKind.Url, .Target = t}
        End If
        If lower.StartsWith("www.", StringComparison.Ordinal) AndAlso rest.Length = 0 Then
            Return New LinePlan() With {.Kind = LineKind.Url, .Target = "https://" & t}
        End If
        If rest.Length = 0 AndAlso Consoles.Contains(lower) Then Return New LinePlan() With {.Kind = LineKind.Console, .Target = first}
        Dim whole = Resolve(folder, t)
        If whole IsNot Nothing AndAlso Directory.Exists(whole) Then Return New LinePlan() With {.Kind = LineKind.ChangeFolder, .Target = whole}
        If whole IsNot Nothing AndAlso File.Exists(whole) Then Return New LinePlan() With {.Kind = LineKind.OpenFile, .Target = whole}
        Return New LinePlan() With {.Kind = LineKind.Program, .Target = first, .Arguments = rest}
    End Function

    ' FileDO's command-line program beside Commander or where FileDO is installed; Nothing = the PATH.
    ' The setup may put Commander into a folder of its own (FILEDO-0508), so the folder the setup
    ' recorded for FileDO comes right after Commander's own.
    Public Function FindFileDoCli() As String
        Dim chosen = Environment.GetEnvironmentVariable("FILEDO_CLI")
        If Not String.IsNullOrEmpty(chosen) AndAlso File.Exists(chosen) Then Return chosen
        Dim here = AppContext.BaseDirectory
        Dim candidates As New List(Of String) From {Path.Combine(here, "filedo.exe")}
        Dim installed = InstalledFileDoFolder()
        If installed IsNot Nothing Then candidates.Add(Path.Combine(installed, "filedo.exe"))
        candidates.Add(Path.GetFullPath(Path.Combine(here, "..", "bin", "filedo.exe")))
        candidates.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Programs", "FileDO", "filedo.exe"))
        candidates.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles), "FileDO", "filedo.exe"))
        Dim direct = candidates.FirstOrDefault(Function(c) File.Exists(c))
        If direct IsNot Nothing Then Return direct
        For Each folderOnPath In If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c)
            Try
                Dim trimmed = folderOnPath.Trim()
                If trimmed.Length = 0 Then Continue For
                Dim candidate = Path.Combine(trimmed, "filedo.exe")
                If File.Exists(candidate) Then Return candidate
            Catch
            End Try
        Next
        Return Nothing
    End Function

    ' The folder FileDO's setup installed into (HKLM\Software\FileDO, InstallPath), or Nothing.
    Friend Function InstalledFileDoFolder() As String
        Try
            Using machine = Microsoft.Win32.RegistryKey.OpenBaseKey(Microsoft.Win32.RegistryHive.LocalMachine, Microsoft.Win32.RegistryView.Registry64),
                  key = machine.OpenSubKey("Software\FileDO")
                Dim value = TryCast(key?.GetValue("InstallPath"), String)
                Return If(String.IsNullOrWhiteSpace(value), Nothing, value.Trim())
            End Using
        Catch
            Return Nothing
        End Try
    End Function

    ' A console that runs one line and stays open: cmd /s /k "<line>".
    Friend Function KeptConsole(line As String, folder As String) As ProcessStartInfo
        Return New ProcessStartInfo("cmd.exe") With {.Arguments = "/s /k """ & line & """", .UseShellExecute = True, .WorkingDirectory = folder}
    End Function

    ' Starts what a plan names; returns the process when one was started (Nothing for a shell open or a
    ' folder change). A program that cannot start throws Win32Exception to the caller.
    Public Function Start(plan As LinePlan, line As String, folder As String, keepConsole As Boolean) As Process
        Dim wd = If(Directory.Exists(If(folder, "")), folder, Environment.GetFolderPath(Environment.SpecialFolder.UserProfile))
        Select Case plan.Kind
            Case LineKind.FileDo
                Dim exe = FindFileDoCli()
                Dim command = If(exe Is Nothing, "filedo", """" & exe & """") & If(plan.Arguments.Length > 0, " " & plan.Arguments, "")
                Return Process.Start(KeptConsole(command, wd))
            Case LineKind.Url
                Process.Start(New ProcessStartInfo(plan.Target) With {.UseShellExecute = True})?.Dispose()
            Case LineKind.Console
                Return Process.Start(New ProcessStartInfo(plan.Target) With {.UseShellExecute = True, .WorkingDirectory = wd})
            Case LineKind.OpenFile
                Process.Start(New ProcessStartInfo(plan.Target) With {.UseShellExecute = True, .WorkingDirectory = wd})?.Dispose()
            Case LineKind.Program
                If keepConsole Then Return Process.Start(KeptConsole(line.Trim(), wd))
                Try
                    Return Process.Start(New ProcessStartInfo(plan.Target, plan.Arguments) With {.UseShellExecute = True, .WorkingDirectory = wd})
                Catch ex As Win32Exception
                    ' Not a program: a cmd command ("dir", "copy ..") runs in a console that stays open.
                    Return Process.Start(KeptConsole(line.Trim(), wd))
                End Try
        End Select
        Return Nothing
    End Function
End Module

' The lines typed before, newest first, kept in the shared settings file. A line with a password is
' never kept (BarSecrets): the settings folder can be carried to another PC.
Public NotInheritable Class CommandHistory
    Public Const Setting As String = "commandline.history"
    Public Const Kept As Integer = 50
    Public ReadOnly Property Lines As New List(Of String)()
    Private _step As Integer = -1

    Public Sub Add(line As String)
        Dim t = If(line, "").Trim()
        If t.Length = 0 Then Return
        _step = -1
        If HoldsPassword(t) Then Return
        Lines.RemoveAll(Function(l) String.Equals(l, t, StringComparison.Ordinal))
        Lines.Insert(0, t)
        If Lines.Count > Kept Then Lines.RemoveRange(Kept, Lines.Count - Kept)
    End Sub

    ' The line names its program first, possibly quoted: an archiver's "-p<password>" counts only then.
    Private Shared Function HoldsPassword(line As String) As Boolean
        Return BarSecrets.HasPassword(line, CommandLineRun.SplitFirst(line).Item1)
    End Function

    ' Up (older = True) and Down through the lines; Nothing past the newest.
    Public Function [Step](older As Boolean) As String
        If Lines.Count = 0 Then Return Nothing
        _step = If(older, Math.Min(Lines.Count - 1, _step + 1), _step - 1)
        If _step < 0 Then
            _step = -1
            Return ""
        End If
        Return Lines(_step)
    End Function

    Public Sub ResetStep()
        _step = -1
    End Sub

    Public Sub Load(file As SettingsStore.SettingsFile)
        Lines.Clear()
        Dim a = TryCast(file.GetNode(Setting), JsonArray)
        If a Is Nothing Then Return
        Dim secret = False
        For Each n In a
            Dim v = TryCast(n, JsonValue)
            Dim s As String = Nothing
            If v IsNot Nothing AndAlso v.TryGetValue(s) AndAlso Not String.IsNullOrWhiteSpace(s) Then
                If HoldsPassword(s) Then
                    secret = True
                ElseIf Lines.Count < Kept Then
                    Lines.Add(s)
                End If
            End If
        Next
        ' A line an earlier version stored leaves the file with the next write of the shared settings.
        If secret Then Save(file)
    End Sub

    Public Sub Save(file As SettingsStore.SettingsFile)
        Dim a As New JsonArray()
        For Each l In Lines
            a.Add(JsonValue.Create(l))
        Next
        file.SetNode(Setting, a)
    End Sub
End Class
