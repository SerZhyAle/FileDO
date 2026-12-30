Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks

' User commands with Total Commander's parameters (FILEDO-0432). The parameters of a user command are
' written as in Total Commander's button bar and start menu:
'
'   %P %T   the active and the other panel's folder, with a trailing backslash
'   %N %M   the name under the cursor in the active and the other panel
'   %O %E   the name under the cursor without its extension, and the extension alone
'   %S %R   the selected names of the active and the other panel; %P%S and %T%R give full paths
'   %L %F   a list file of the selection: full paths / names only, in the old (ANSI) code page
'   %D %d   the same with short names, in the DOS (OEM) code page
'   %UL %UF the list file in UTF-8, %WL %WF in UTF-16
'   lower case (%p %n %s %l %f ..) uses short (8.3) names; %% is a percent sign
'   ? first  shows the final parameters and lets the owner change them before anything runs
'
' The program starts directly (CreateProcess), never through a shell string: a value that needs quotes
' gets them by the target's rules (Windows argument rules for a program, cmd's for a .bat/.cmd), so a
' name with spaces, an apostrophe, an ampersand or non-Latin letters arrives as one argument. List
' files and the copies of items that are not plain files live in Commander's temporary folder and are
' removed when the run ends. FileDO's own command line may run as a job (Start, Background, Queue).

' What the parameters are expanded against: the two panels' folders, cursors and selections.
Public NotInheritable Class CommandScope
    Public Property Folder As String = ""
    Public Property OtherFolder As String = ""
    Public Property Cursor As String = ""
    Public Property OtherCursor As String = ""
    ' Names in Folder: the marked rows, else the row under the cursor.
    Public ReadOnly Property Selected As New List(Of String)()
    Public ReadOnly Property OtherSelected As New List(Of String)()
    ' The selected names that are folders (a file-kind filter never fits a folder).
    Public ReadOnly Property SelectedFolders As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

    Public Shared Function FromContext(c As ActionContext) As CommandScope
        Dim scope As New CommandScope() With {.Folder = If(c.Folder, "")}
        If c.CursorItem IsNot Nothing AndAlso Not c.CursorItem.IsParent Then scope.Cursor = c.CursorItem.Name
        For Each item In c.Items
            scope.Selected.Add(item.Name)
            If item.IsFolder Then scope.SelectedFolders.Add(item.Name)
        Next
        Dim other = c.OtherHost
        If other IsNot Nothing Then
            scope.OtherFolder = If(other.View.Folder, "")
            Dim list = other.View.List
            Dim oc = ActionContext.ForSelection(scope.OtherFolder, list.Items, list.CursorItem)
            If list.CursorItem IsNot Nothing AndAlso Not list.CursorItem.IsParent Then scope.OtherCursor = list.CursorItem.Name
            scope.OtherSelected.AddRange(oc.Items.Select(Function(i) i.Name))
        End If
        Return scope
    End Function

    ' The same scope for one of its items (a command run once per file).
    Public Function ForOne(name As String) As CommandScope
        Dim one As New CommandScope() With {.Folder = Folder, .OtherFolder = OtherFolder, .Cursor = name, .OtherCursor = OtherCursor}
        one.Selected.Add(name)
        If SelectedFolders.Contains(name) Then one.SelectedFolders.Add(name)
        one.OtherSelected.AddRange(OtherSelected)
        Return one
    End Function

    Public Function WithFolder(folder As String) As CommandScope
        Dim copy As New CommandScope() With {.Folder = folder, .OtherFolder = OtherFolder, .Cursor = Cursor, .OtherCursor = OtherCursor}
        copy.Selected.AddRange(Selected)
        copy.OtherSelected.AddRange(OtherSelected)
        For Each f In SelectedFolders
            copy.SelectedFolders.Add(f)
        Next
        Return copy
    End Function
End Class

' The kinds of a list file.
Public Enum ListCoding
    Ansi
    Oem
    Utf8
    Utf16
End Enum

' The result of one expansion: the final parameters, whether to show them first, the list files written.
Public NotInheritable Class Expansion
    Public Property Arguments As String = ""
    Public Property Preview As Boolean
    Public ReadOnly Property ListFiles As New List(Of String)()
    ' A text key when the parameters cannot be passed safely, with the value it names.
    Public Property Problem As String
    Public Property ProblemValue As String = ""
End Class

' Commander's temporary folder: list files and copies of items that are not plain files.
Public Module CommanderTemp
    Public Const FolderSetting As String = "temp.folder"
    Public Const DeviceCopyPrefix As String = "device-copy-"
    Public Const DeviceCopyLockFileName As String = ".lock"
    Public Property RootOverride As String
    Private _chosen As String

    ' The folder the owner chose for temporary files (FILEDO-1089); Windows' own one until then, and while
    ' the chosen one is away (a drive that was unplugged).
    Public ReadOnly Property Base As String
        Get
            Dim folder = _chosen
            Return If(folder IsNot Nothing AndAlso Directory.Exists(folder), folder, Path.GetTempPath())
        End Get
    End Property

    Public ReadOnly Property Root As String
        Get
            Return If(RootOverride, Path.Combine(Base, "FileDO", "Commander"))
        End Get
    End Property

    ' What belongs to secret containers stays in the user's own profile, which other users cannot read.
    Public ReadOnly Property PrivateRoot As String
        Get
            Return If(RootOverride, Path.Combine(Path.GetTempPath(), "FileDO", "Commander"))
        End Get
    End Property

    ' Takes effect at once: every new temporary file goes to the new place.
    Public Sub Choose(folder As String)
        _chosen = If(String.IsNullOrWhiteSpace(folder), Nothing, folder.Trim())
    End Sub

    ' The text key of why a folder cannot hold the temporary files; Nothing = it can. The folder is made.
    Public Function Refusal(folder As String) As String
        If String.IsNullOrWhiteSpace(folder) Then Return Nothing
        Dim wanted = folder.Trim()
        Try
            If wanted.StartsWith("\\", StringComparison.Ordinal) OrElse Not Path.IsPathFullyQualified(wanted) Then Return "temp.notLocal"
            If New DriveInfo(Path.GetPathRoot(wanted)).DriveType = DriveType.Network Then Return "temp.notLocal"
            Directory.CreateDirectory(wanted)
            Dim probe = Path.Combine(wanted, "filedo-" & Guid.NewGuid().ToString("N") & ".tmp")
            Using New FileStream(probe, FileMode.CreateNew, FileAccess.Write, FileShare.None, 1, FileOptions.DeleteOnClose)
            End Using
            Return Nothing
        Catch
            Return "temp.notWritable"
        End Try
    End Function

    Private Function TryRemoveOrphanedDeviceCopy(dir As DirectoryInfo) As Boolean
        Dim lockPath = Path.Combine(dir.FullName, DeviceCopyLockFileName)
        If File.Exists(lockPath) Then
            Try
                Using probe = New FileStream(lockPath, FileMode.Open, FileAccess.ReadWrite, FileShare.None, 1, FileOptions.DeleteOnClose)
                End Using
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                Return False
            End Try
        End If
        For attempt = 1 To 3
            Try
                dir.Refresh()
                If Not dir.Exists Then Return True
                dir.Delete(True)
                Return True
            Catch ex As DirectoryNotFoundException
                Return True
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
                If attempt >= 3 Then Return False
                Thread.Sleep(20)
            Catch
                Return False
            End Try
        Next
        Return False
    End Function

    ' Removes unlocked crash-residue device-copy-* folders immediately while preserving any folder with a held lock.
    Public Sub SweepOrphanedDeviceCopies(Optional root As String = Nothing)
        Dim folder = If(root, CommanderTemp.Root)
        Try
            If Not Directory.Exists(folder) Then Return
            For Each entry In New DirectoryInfo(folder).EnumerateDirectories(DeviceCopyPrefix & "*")
                TryRemoveOrphanedDeviceCopy(entry)
            Next
        Catch
        End Try
    End Sub

    ' What an earlier run left behind (a crash, a job that never ended) goes after a day;
    ' unlocked device-copy-* crash residue goes immediately.
    Public Sub Sweep(Optional root As String = Nothing)
        Dim folder = If(root, CommanderTemp.Root)
        Try
            If Not Directory.Exists(folder) Then Return
            Dim limit = DateTime.UtcNow.AddDays(-1)
            For Each entry In New DirectoryInfo(folder).EnumerateFileSystemInfos()
                If TypeOf entry Is DirectoryInfo AndAlso entry.Name.StartsWith(DeviceCopyPrefix, StringComparison.OrdinalIgnoreCase) Then
                    TryRemoveOrphanedDeviceCopy(DirectCast(entry, DirectoryInfo))
                    Continue For
                End If
                If entry.LastWriteTimeUtc >= limit Then Continue For
                Try
                    If TypeOf entry Is DirectoryInfo Then DirectCast(entry, DirectoryInfo).Delete(True) Else entry.Delete()
                Catch
                End Try
            Next
        Catch
        End Try
    End Sub
End Module

' Short names, code pages and the Windows argument splitter.
Public Module NativeNames

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function GetShortPathNameW(longPath As String, buffer As StringBuilder, size As Integer) As Integer
    End Function

    <DllImport("kernel32.dll")>
    Private Function GetACP() As Integer
    End Function

    <DllImport("kernel32.dll")>
    Private Function GetOEMCP() As Integer
    End Function

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function CommandLineToArgvW(cmdLine As String, ByRef count As Integer) As IntPtr
    End Function

    <DllImport("kernel32.dll")>
    Private Function LocalFree(handle As IntPtr) As IntPtr
    End Function

    Private _registered As Integer

    ' The 8.3 form of a path; the path itself when the volume keeps no short names.
    Public Function ShortPath(longPath As String) As String
        If String.IsNullOrEmpty(longPath) Then Return longPath
        Try
            Dim sb As New StringBuilder(1024)
            Dim n = GetShortPathNameW(longPath, sb, sb.Capacity)
            If n > 0 AndAlso n < sb.Capacity Then Return sb.ToString()
        Catch
        End Try
        Return longPath
    End Function

    ' The code page of a list file; UTF-8 and UTF-16 carry every name.
    Public Function EncodingOf(coding As ListCoding) As Encoding
        Select Case coding
            Case ListCoding.Utf8
                Return New UTF8Encoding(False)
            Case ListCoding.Utf16
                Return New UnicodeEncoding(False, True)
        End Select
        If Interlocked.Exchange(_registered, 1) = 0 Then Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)
        Dim cp = If(coding = ListCoding.Oem, GetOEMCP(), GetACP())
        Return Encoding.GetEncoding(cp, New EncoderReplacementFallback("?"), New DecoderReplacementFallback("?"))
    End Function

    Public Function Fits(enc As Encoding, text As String) As Boolean
        Return enc.GetString(enc.GetBytes(text)) = text
    End Function

    ' How a program started with this command line sees its arguments (CommandLineToArgvW).
    Public Function SplitArguments(arguments As String) As List(Of String)
        Dim result As New List(Of String)()
        If String.IsNullOrWhiteSpace(arguments) Then Return result
        Dim count = 0
        Dim handle = CommandLineToArgvW("x " & arguments, count)
        If handle = IntPtr.Zero Then Return result
        Try
            For i = 1 To count - 1
                result.Add(Marshal.PtrToStringUni(Marshal.ReadIntPtr(handle, i * IntPtr.Size)))
            Next
        Finally
            LocalFree(handle)
        End Try
        Return result
    End Function
End Module

' Total Commander's placeholders.
Public NotInheritable Class PlaceholderExpander

    ' Where list files go.
    Public Property ListFolder As String = ""
    ' True for a .bat or .cmd program: cmd reads its line, so its special characters are quoted too.
    Public Property ForBatch As Boolean
    Public Property ShortOf As Func(Of String, String) = AddressOf NativeNames.ShortPath

    Public Const MaxLength As Integer = 32000

    Private Shared ReadOnly CmdSpecial As Char() = {"&"c, "|"c, "<"c, ">"c, "^"c, "("c, ")"c, ","c, ";"c, "="c, "!"c, "'"c, "+"c, "`"c, "~"c, "["c, "]"c, "{"c, "}"c}

    ' One piece of a word: text as written, or a placeholder's value (one or many).
    Private NotInheritable Class Piece
        Public Text As String = ""
        Public Values As List(Of String)
        Public Quoted As Boolean
    End Class

    Private Function WithSlash(folder As String) As String
        If String.IsNullOrEmpty(folder) Then Return ""
        Return If(folder.EndsWith("\", StringComparison.Ordinal) OrElse folder.EndsWith("/", StringComparison.Ordinal), folder, folder & "\")
    End Function

    Private Function ShortName(folder As String, name As String) As String
        If String.IsNullOrEmpty(name) Then Return name
        Return Path.GetFileName(ShortOf(Path.Combine(folder, name)))
    End Function

    Private Shared Function BaseOf(name As String) As String
        Dim ext = PanelItem.ExtensionOf(name)
        Return If(ext.Length = 0, name, name.Substring(0, name.Length - ext.Length - 1))
    End Function

    ' The value of one placeholder letter (with its U/W prefix); Nothing for an unknown one.
    Private Function Value(prefix As Char, letter As Char, scope As CommandScope, result As Expansion) As List(Of String)
        Dim lower = Char.IsLower(letter)
        Dim one = Function(s As String) New List(Of String) From {If(s, "")}
        If prefix <> ChrW(0) Then
            Dim coding = If(prefix = "U"c, ListCoding.Utf8, ListCoding.Utf16)
            Return one(WriteList(scope, Char.ToUpperInvariant(letter) = "L"c, lower, coding, result))
        End If
        Select Case letter
            Case "P"c, "p"c
                Return one(WithSlash(If(lower, ShortOf(scope.Folder), scope.Folder)))
            Case "T"c, "t"c
                Return one(WithSlash(If(lower, ShortOf(scope.OtherFolder), scope.OtherFolder)))
            Case "N"c, "n"c
                Return one(If(lower, ShortName(scope.Folder, scope.Cursor), scope.Cursor))
            Case "M"c, "m"c
                Return one(If(lower, ShortName(scope.OtherFolder, scope.OtherCursor), scope.OtherCursor))
            Case "O"c, "o"c
                Return one(BaseOf(If(lower, ShortName(scope.Folder, scope.Cursor), scope.Cursor)))
            Case "E"c, "e"c
                Return one(PanelItem.ExtensionOf(If(lower, ShortName(scope.Folder, scope.Cursor), scope.Cursor)))
            Case "S"c, "s"c
                Return scope.Selected.Select(Function(n) If(lower, ShortName(scope.Folder, n), n)).ToList()
            Case "R"c, "r"c
                Return scope.OtherSelected.Select(Function(n) If(lower, ShortName(scope.OtherFolder, n), n)).ToList()
            Case "L"c, "l"c
                Return one(WriteList(scope, True, lower, ListCoding.Ansi, result))
            Case "F"c, "f"c
                Return one(WriteList(scope, False, lower, ListCoding.Ansi, result))
            Case "D"c
                Return one(WriteList(scope, True, True, ListCoding.Oem, result))
            Case "d"c
                Return one(WriteList(scope, False, True, ListCoding.Oem, result))
        End Select
        Return Nothing
    End Function

    ' Writes a list file of the selection and answers its path. In a code page that cannot hold a name,
    ' the name's short form is written (as Total Commander does), else the name with "?" for what is lost.
    Private Function WriteList(scope As CommandScope, withPath As Boolean, shortNames As Boolean, coding As ListCoding, result As Expansion) As String
        Dim enc = NativeNames.EncodingOf(coding)
        Dim lines As New List(Of String)()
        For Each name In scope.Selected
            Dim full = Path.Combine(scope.Folder, name)
            Dim line = If(withPath, full, name)
            If shortNames OrElse Not NativeNames.Fits(enc, line) Then
                Dim shortFull = ShortOf(full)
                Dim shortLine = If(withPath, shortFull, Path.GetFileName(shortFull))
                If shortNames OrElse NativeNames.Fits(enc, shortLine) Then line = shortLine
            End If
            lines.Add(line)
        Next
        Directory.CreateDirectory(ListFolder)
        Dim file = Path.Combine(ListFolder, "list-" & Guid.NewGuid().ToString("N").Substring(0, 12) & ".txt")
        Dim text = String.Join(vbCrLf, lines) & If(lines.Count > 0, vbCrLf, "")
        Dim bytes = enc.GetBytes(text)
        If coding = ListCoding.Utf16 Then bytes = enc.GetPreamble().Concat(bytes).ToArray()
        IO.File.WriteAllBytes(file, bytes)
        result.ListFiles.Add(file)
        Return file
    End Function

    ' One argument as the target reads it.
    Public Function Quote(arg As String) As String
        If ForBatch Then
            If arg.Length > 0 AndAlso Not arg.Any(Function(ch) Char.IsWhiteSpace(ch) OrElse CmdSpecial.Contains(ch)) Then Return arg
            Return """" & arg & """"
        End If
        Return ArgQuoting.EscapeArg(arg)
    End Function

    Public Function Expand(parameters As String, scope As CommandScope) As Expansion
        Dim result As New Expansion()
        Dim text = If(parameters, "")
        Dim trimmed = text.TrimStart()
        If trimmed.StartsWith("?", StringComparison.Ordinal) Then
            result.Preview = True
            text = trimmed.Substring(1)
        End If
        Dim output As New StringBuilder()
        Dim word As New List(Of Piece)()
        Dim inQuotes = False
        Dim hadQuotes = False
        Dim i = 0
        While i < text.Length
            Dim ch = text(i)
            If Char.IsWhiteSpace(ch) AndAlso Not inQuotes Then
                FlushWord(word, hadQuotes, output, result)
                hadQuotes = False
                output.Append(ch)
                i += 1
                Continue While
            End If
            If ch = """"c Then
                inQuotes = Not inQuotes
                hadQuotes = True
                word.Add(New Piece() With {.Text = """"})
                i += 1
                Continue While
            End If
            If ch = "%"c AndAlso i + 1 < text.Length Then
                Dim nx = text(i + 1)
                If nx = "%"c Then
                    word.Add(New Piece() With {.Text = "%"})
                    i += 2
                    Continue While
                End If
                Dim prefix = ChrW(0)
                Dim letter = nx
                Dim length = 2
                If (nx = "U"c OrElse nx = "W"c) AndAlso i + 2 < text.Length AndAlso "LlFf".IndexOf(text(i + 2)) >= 0 Then
                    prefix = nx
                    letter = text(i + 2)
                    length = 3
                End If
                Dim values = Value(prefix, letter, scope, result)
                If values IsNot Nothing Then
                    If ForBatch AndAlso result.Problem Is Nothing Then
                        Dim bad = values.FirstOrDefault(Function(v) v.Contains("%"c) OrElse v.Contains(""""c))
                        If bad IsNot Nothing Then
                            result.Problem = "ucmd.batchPercent"
                            result.ProblemValue = bad
                        End If
                    End If
                    word.Add(New Piece() With {.Values = values, .Quoted = inQuotes})
                    i += length
                    Continue While
                End If
            End If
            word.Add(New Piece() With {.Text = ch.ToString()})
            i += 1
        End While
        FlushWord(word, hadQuotes, output, result)
        result.Arguments = output.ToString()
        If result.Problem Is Nothing AndAlso result.Arguments.Length > MaxLength Then result.Problem = "ucmd.tooLong"
        Return result
    End Function

    ' A word with quotes written by the owner keeps them: values go in as they are (a trailing backslash
    ' before a closing quote is doubled, so the quote still closes). A word without quotes is quoted
    ' where its value needs it; a list placeholder (%S, %R) makes one argument per name, with the rest
    ' of the word around each (so %P%S gives full paths).
    Private Sub FlushWord(word As List(Of Piece), hadQuotes As Boolean, output As StringBuilder, result As Expansion)
        If word.Count = 0 Then Return
        If hadQuotes Then
            For k = 0 To word.Count - 1
                Dim p = word(k)
                If p.Values Is Nothing Then
                    output.Append(p.Text)
                    Continue For
                End If
                Dim v = String.Join(" ", p.Values.Select(Function(x) If(p.Quoted, x, Quote(x))))
                If p.Quoted AndAlso Not ForBatch AndAlso v.EndsWith("\", StringComparison.Ordinal) AndAlso
                   k + 1 < word.Count AndAlso word(k + 1).Values Is Nothing AndAlso word(k + 1).Text = """" Then v &= "\"
                output.Append(v)
            Next
        Else
            Dim listAt = word.FindIndex(Function(p) p.Values IsNot Nothing AndAlso p.Values.Count <> 1)
            If listAt < 0 Then
                Dim whole = String.Concat(word.Select(Function(p) If(p.Values Is Nothing, p.Text, p.Values(0))))
                output.Append(Quote(whole))
            Else
                Dim before = String.Concat(word.Take(listAt).Select(Function(p) If(p.Values Is Nothing, p.Text, String.Join(" ", p.Values))))
                Dim after = String.Concat(word.Skip(listAt + 1).Select(Function(p) If(p.Values Is Nothing, p.Text, String.Join(" ", p.Values))))
                output.Append(String.Join(" ", word(listAt).Values.Select(Function(n) Quote(before & n & after))))
            End If
        End If
        word.Clear()
    End Sub
End Class

' Where a program is: as written, in the command's folder, beside Commander, in Windows, on the PATH, or
' registered under App Paths. Nothing when it is nowhere.
Public Module ProgramLocator

    Public Function Find(program As String, Optional workingFolder As String = Nothing) As String
        Dim p = Environment.ExpandEnvironmentVariables(If(program, "").Trim().Trim(""""c))
        If p.Length = 0 Then Return Nothing
        Try
            If Path.IsPathRooted(p) Then Return If(File.Exists(p), Path.GetFullPath(p), Nothing)
            Dim names As New List(Of String)()
            If Path.HasExtension(p) Then
                names.Add(p)
            Else
                Dim exts = If(Environment.GetEnvironmentVariable("PATHEXT"), ".COM;.EXE;.BAT;.CMD").Split(";"c)
                names.AddRange(exts.Where(Function(e) e.Length > 0).Select(Function(e) p & e.ToLowerInvariant()))
            End If
            Dim folders As New List(Of String)()
            If Not String.IsNullOrEmpty(workingFolder) Then folders.Add(workingFolder)
            folders.Add(AppContext.BaseDirectory)
            If p.IndexOfAny({"\"c, "/"c}) < 0 Then
                folders.Add(Environment.SystemDirectory)
                folders.Add(Environment.GetFolderPath(Environment.SpecialFolder.Windows))
                folders.AddRange(If(Environment.GetEnvironmentVariable("PATH"), "").Split({";"c}, StringSplitOptions.RemoveEmptyEntries))
            End If
            For Each folder In folders
                For Each n In names
                    Dim candidate As String
                    Try
                        candidate = Path.GetFullPath(Path.Combine(folder.Trim().Trim(""""c), n))
                    Catch
                        Continue For
                    End Try
                    If File.Exists(candidate) Then Return candidate
                Next
            Next
            If p.IndexOfAny({"\"c, "/"c}) < 0 Then
                For Each n In names.Where(Function(x) x.EndsWith(".exe", StringComparison.OrdinalIgnoreCase))
                    Dim registered = AppPath(n)
                    If registered IsNot Nothing Then Return registered
                Next
            End If
        Catch ex As Exception When TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException OrElse TypeOf ex Is IOException
        End Try
        Return Nothing
    End Function

    Private Function AppPath(name As String) As String
        For Each hive In {Microsoft.Win32.Registry.CurrentUser, Microsoft.Win32.Registry.LocalMachine}
            Try
                Using key = hive.OpenSubKey("SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\" & name)
                    Dim v = TryCast(key?.GetValue(""), String)
                    If Not String.IsNullOrWhiteSpace(v) Then
                        v = Environment.ExpandEnvironmentVariables(v.Trim().Trim(""""c))
                        If File.Exists(v) Then Return v
                    End If
                End Using
            Catch
            End Try
        Next
        Return Nothing
    End Function

    ' The first of the usual install places that holds the program.
    Public Function FindInstalled(exe As String, places As IEnumerable(Of String)) As String
        Dim found = Find(exe)
        If found IsNot Nothing Then Return found
        Dim roots = {Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles),
                     Environment.GetFolderPath(Environment.SpecialFolder.ProgramFilesX86),
                     Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Programs"),
                     Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData)}
        For Each place In places
            For Each baseDir In roots.Where(Function(r) Not String.IsNullOrEmpty(r)).Distinct(StringComparer.OrdinalIgnoreCase)
                Dim candidate = Path.Combine(baseDir, place)
                If File.Exists(candidate) Then Return candidate
            Next
        Next
        Return Nothing
    End Function
End Module

' Items that are not plain files (inside an archive, on a phone) are copied to a temporary place before
' a program gets them. M5 (FILEDO-0385) registers its panels' sources here.
Public Interface IVirtualSource
    ' True when this source serves the folder (its panels' path form).
    Function Owns(folder As String) As Boolean
    ' Copies one item of the folder into target and answers the copy's path.
    Function CopyOut(folder As String, name As String, target As String) As String
End Interface

Public Module VirtualItems
    Public ReadOnly Property Sources As New List(Of IVirtualSource)()
End Module

' How a program is started; the self-test records instead.
Public Interface IProgramLauncher
    Function Start(info As ProcessStartInfo) As Process
End Interface

Public NotInheritable Class ProcessLauncher
    Implements IProgramLauncher
    Public Function Start(info As ProcessStartInfo) As Process Implements IProgramLauncher.Start
        Return Process.Start(info)
    End Function
End Class

Public Enum UserRunOutcome
    Started
    Cancelled
    Missing
    Refused
    Failed
End Enum

Public NotInheritable Class UserRunResult
    Public Property Outcome As UserRunOutcome
    ' The text key of the message and the value it names.
    Public Property MessageKey As String = ""
    Public Property MessageValue As String = ""
    Public Property ProgramPath As String = ""
    Public Property Runs As Integer
    Public Property Jobs As Integer
    ' Ends when everything the run left in the temporary folder is gone.
    Public Property Finished As Task = Task.CompletedTask
End Class

' What a run leaves in the temporary folder, removed when the last program or job of the run ends.
Friend NotInheritable Class RunLeftovers
    Private ReadOnly _paths As New List(Of String)()
    Private _pending As Integer = 1
    Private ReadOnly _done As New TaskCompletionSource(Of Boolean)(TaskCreationOptions.RunContinuationsAsynchronously)

    Public ReadOnly Property Finished As Task
        Get
            Return _done.Task
        End Get
    End Property

    Public Sub Add(p As String)
        SyncLock _paths
            _paths.Add(p)
        End SyncLock
    End Sub

    Public Sub Hold()
        Interlocked.Increment(_pending)
    End Sub

    Public Sub Release()
        If Interlocked.Decrement(_pending) <> 0 Then Return
        Dim list As List(Of String)
        SyncLock _paths
            list = _paths.ToList()
        End SyncLock
        For Each p In list
            Try
                If Directory.Exists(p) Then Directory.Delete(p, True) Else If File.Exists(p) Then File.Delete(p)
            Catch
            End Try
        Next
        _done.TrySetResult(True)
    End Sub
End Class

' Runs a user command: finds the program, copies virtual items out, expands the parameters (once for
' all, or once per file), shows them first when they start with "?", and starts the program - or, for
' FileDO's own command line in Background or Queue, hands it to the job host.
Public NotInheritable Class UserCommandRunner

    Public Property Launcher As IProgramLauncher = New ProcessLauncher()
    ' The "?" preview: the final parameters in, the changed ones out, Nothing = do not run.
    Public Property Preview As Func(Of String, String)
    ' Hands FileDO's arguments to the job host with the place, the working folder and what to do when the
    ' job ends; False when it was not taken. Nothing = no job host (Start only).
    Public Property SubmitJob As Func(Of List(Of String), JobChoice, String, Action, Boolean)
    ' The queue for a command that names none; Nothing = cancelled.
    Public Property AskQueue As Func(Of JobChoice)
    Public Property TempRoot As String = CommanderTemp.Root
    Public Property Sources As IList(Of IVirtualSource) = VirtualItems.Sources
    ' Once per file with Start: each program run ends before the next starts.
    Public Property WaitEach As Boolean = True

    Public Shared Function IsFileDo(programPath As String) As Boolean
        Return String.Equals(Path.GetFileNameWithoutExtension(If(programPath, "")), "filedo", StringComparison.OrdinalIgnoreCase)
    End Function

    Public Shared Function IsBatch(programPath As String) As Boolean
        Dim ext = Path.GetExtension(If(programPath, "")).ToLowerInvariant()
        Return ext = ".bat" OrElse ext = ".cmd"
    End Function

    ' Whether a command fits the selection: no kinds = any; else every selected item is a file of one of them.
    Public Shared Function Fits(command As UserCommand, scope As CommandScope) As Boolean
        Dim kinds = KindsOf(command.FileKinds)
        If kinds.Count = 0 Then Return True
        If scope.Selected.Count = 0 Then Return False
        Return scope.Selected.All(Function(n) Not scope.SelectedFolders.Contains(n) AndAlso kinds.Contains(PanelItem.ExtensionOf(n).ToLowerInvariant()))
    End Function

    Public Shared Function KindsOf(text As String) As HashSet(Of String)
        Return New HashSet(Of String)(If(text, "").Split({" "c, ","c, ";"c}, StringSplitOptions.RemoveEmptyEntries).
                                      Select(Function(k) k.Trim().TrimStart("*"c, "."c).ToLowerInvariant()).Where(Function(k) k.Length > 0),
                                      StringComparer.OrdinalIgnoreCase)
    End Function

    Private Function Fail(outcome As UserRunOutcome, key As String, value As String, leftovers As RunLeftovers) As UserRunResult
        leftovers.Release()
        Return New UserRunResult() With {.Outcome = outcome, .MessageKey = key, .MessageValue = If(value, ""), .Finished = leftovers.Finished}
    End Function

    Public Function Run(command As UserCommand, scope As CommandScope) As UserRunResult
        Dim leftovers As New RunLeftovers()
        Dim runFolder = Path.Combine(TempRoot, "run-" & Guid.NewGuid().ToString("N").Substring(0, 12))
        leftovers.Add(runFolder)
        Dim shownName = If(String.IsNullOrWhiteSpace(command.Program), command.Name, command.Program)
        Dim program = ProgramLocator.Find(command.Program, If(String.IsNullOrEmpty(command.WorkingFolder), Nothing, command.WorkingFolder))
        If program Is Nothing Then Return Fail(UserRunOutcome.Missing, "ucmd.missing", shownName, leftovers)

        ' Items that are not plain files: copied into the run's folder, which then stands for the panel.
        Dim source = If(Sources, New List(Of IVirtualSource)()).FirstOrDefault(Function(s) s.Owns(scope.Folder))
        If source IsNot Nothing Then
            Dim copies = Path.Combine(runFolder, "items")
            Directory.CreateDirectory(copies)
            Try
                For Each name In scope.Selected.Concat({scope.Cursor}).Where(Function(n) Not String.IsNullOrEmpty(n)).Distinct(StringComparer.OrdinalIgnoreCase)
                    source.CopyOut(scope.Folder, name, copies)
                Next
            Catch ex As Exception
                Return Fail(UserRunOutcome.Failed, "ucmd.copyFailed", ex.Message, leftovers)
            End Try
            scope = scope.WithFolder(copies)
        End If

        Dim workingFolder = command.WorkingFolder
        If String.IsNullOrWhiteSpace(workingFolder) Then
            workingFolder = scope.Folder
        Else
            workingFolder = Environment.ExpandEnvironmentVariables(workingFolder).Replace("%P", scope.Folder).Replace("%T", scope.OtherFolder)
        End If
        If Not Directory.Exists(If(workingFolder, "")) Then workingFolder = Path.GetDirectoryName(program)

        Dim asJob = IsFileDo(program) AndAlso command.RunMode <> ButtonRunMode.Start AndAlso SubmitJob IsNot Nothing
        Dim choice As JobChoice = Nothing
        If asJob Then
            If command.RunMode = ButtonRunMode.Queue Then
                choice = If(JobPlanner.ValidQueueName(command.Queue),
                            New JobChoice() With {.Place = JobPlace.Queue, .QueueName = command.Queue}, AskQueue?.Invoke())
                If choice Is Nothing Then Return Fail(UserRunOutcome.Cancelled, "", "", leftovers)
            Else
                choice = New JobChoice() With {.Place = JobPlace.Background}
            End If
        End If

        Dim expander As New PlaceholderExpander() With {.ListFolder = runFolder, .ForBatch = IsBatch(program)}
        Dim scopes = If(command.PerFile AndAlso scope.Selected.Count > 1,
                        scope.Selected.Select(Function(n) scope.ForOne(n)).ToList(), New List(Of CommandScope) From {scope})
        Dim result As New UserRunResult() With {.Outcome = UserRunOutcome.Started, .ProgramPath = program, .Finished = leftovers.Finished}
        For Each one In scopes
            Dim exp = expander.Expand(command.Parameters, one)
            If exp.Problem IsNot Nothing Then
                Dim failed = Fail(UserRunOutcome.Refused, exp.Problem, exp.ProblemValue, leftovers)
                failed.Runs = result.Runs
                Return failed
            End If
            Dim arguments = exp.Arguments
            If exp.Preview AndAlso Preview IsNot Nothing Then
                arguments = Preview.Invoke(arguments)
                If arguments Is Nothing Then
                    Dim cancelled = Fail(UserRunOutcome.Cancelled, "", "", leftovers)
                    cancelled.Runs = result.Runs
                    Return cancelled
                End If
            End If
            If asJob Then
                leftovers.Hold()
                Dim taken = False
                Try
                    taken = SubmitJob.Invoke(NativeNames.SplitArguments(arguments), choice, workingFolder, AddressOf leftovers.Release)
                Catch
                End Try
                If Not taken Then
                    leftovers.Release()
                    Return Fail(UserRunOutcome.Refused, "", "", leftovers)
                End If
                result.Jobs += 1
                Continue For
            End If
            Dim info As New ProcessStartInfo(program, arguments) With {.WorkingDirectory = workingFolder}
            Dim ext = Path.GetExtension(program).ToLowerInvariant()
            If command.RunAsAdmin Then
                info.UseShellExecute = True
                info.Verb = "runas"
            Else
                info.UseShellExecute = Not (ext = ".exe" OrElse ext = ".com" OrElse ext = ".bat" OrElse ext = ".cmd")
            End If
            Dim started As Process
            Try
                started = Launcher.Start(info)
            Catch ex As Win32Exception When ex.NativeErrorCode = 1223
                Dim cancelled = Fail(UserRunOutcome.Cancelled, "", "", leftovers)
                cancelled.Runs = result.Runs
                Return cancelled
            Catch ex As Exception When TypeOf ex Is Win32Exception OrElse TypeOf ex Is InvalidOperationException OrElse TypeOf ex Is IOException
                Dim failed = Fail(UserRunOutcome.Failed, "cmdline.failed", shownName, leftovers)
                failed.Runs = result.Runs
                Return failed
            End Try
            result.Runs += 1
            If started Is Nothing Then Continue For
            If scopes.Count > 1 AndAlso WaitEach Then
                Try
                    started.WaitForExit()
                Catch
                End Try
                started.Dispose()
                Continue For
            End If
            leftovers.Hold()
            Dim p = started
            Task.Run(Sub()
                         Try
                             p.WaitForExit()
                         Catch
                         Finally
                             p.Dispose()
                             leftovers.Release()
                         End Try
                     End Sub)
        Next
        leftovers.Release()
        Return result
    End Function
End Class

' Other programs the owner uses, hung on the user menu the same way when they are installed, each with
' the file kinds it fits.
Public Module HelperPrograms

    Private NotInheritable Class Helper
        Public Id As String
        Public Exe As String
        Public Places As String()
        Public Parameters As String
        Public Kinds As String
    End Class

    Private ReadOnly Table As Helper() = {
        New Helper With {.Id = "helper.7zip", .Exe = "7zG.exe", .Places = {"7-Zip\7zG.exe"}, .Parameters = "a -- ""%T%O.7z"" %P%S", .Kinds = ""},
        New Helper With {.Id = "helper.bcompare", .Exe = "BCompare.exe", .Places = {"Beyond Compare 5\BCompare.exe", "Beyond Compare 4\BCompare.exe"},
                         .Parameters = "%P%N %T%M", .Kinds = ""},
        New Helper With {.Id = "helper.everything", .Exe = "Everything.exe", .Places = {"Everything\Everything.exe"}, .Parameters = "-path %P", .Kinds = ""},
        New Helper With {.Id = "helper.potplayer", .Exe = "PotPlayerMini64.exe", .Places = {"DAUM\PotPlayer\PotPlayerMini64.exe", "PotPlayer\PotPlayerMini64.exe"},
                         .Parameters = "%P%S", .Kinds = "mp4 mkv avi mov wmv webm m4v mpg mpeg ts m2ts flv 3gp mp3 flac wav ogg m4a aac opus wma"},
        New Helper With {.Id = "helper.sumatra", .Exe = "SumatraPDF.exe", .Places = {"SumatraPDF\SumatraPDF.exe"},
                         .Parameters = "%P%S", .Kinds = "pdf epub mobi djvu xps oxps cbz cbr cb7 fb2 chm"},
        New Helper With {.Id = "helper.notepadpp", .Exe = "notepad++.exe", .Places = {"Notepad++\notepad++.exe"}, .Parameters = "%P%S", .Kinds = ""}
    }

    ' A user command for each helper program found on this PC (its caption is a text key: "ucmd.<id>").
    Public Function Found(Optional finder As Func(Of String, String(), String) = Nothing) As List(Of UserCommand)
        Dim locate = If(finder, Function(exe As String, places As String()) ProgramLocator.FindInstalled(exe, places))
        Dim list As New List(Of UserCommand)()
        For Each h In Table
            Dim program = locate(h.Exe, h.Places)
            If program Is Nothing Then Continue For
            list.Add(New UserCommand() With {.Id = h.Id, .Name = "", .Program = program, .Parameters = h.Parameters, .FileKinds = h.Kinds})
        Next
        Return list
    End Function

    Public ReadOnly Property Ids As IEnumerable(Of String)
        Get
            Return Table.Select(Function(h) h.Id)
        End Get
    End Property
End Module
