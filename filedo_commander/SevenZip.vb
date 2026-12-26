Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports Microsoft.Win32

' 7-Zip through its command-line program (FILEDO-0445). Commander reads no 7z, rar, tar, gz or iso itself
' and ships no 7-Zip: it finds the installed 7z.exe, asks it who it is, and lists with "l -slt" (the
' machine-readable listing). Every argument goes through ProcessStartInfo.ArgumentList - no shell
' string - names travel in UTF-8 list files, every call has a time limit and a stop.
Public NotInheritable Class SevenZipCopy
    Public Property Path As String
    Public Property Version As String = ""
End Class

Public Enum ArchivePackRoute
    FileDoZip
    SevenZip
End Enum

Public NotInheritable Class ArchivePackOptions
    Public Property Format As String = "zip"
    ' -1 means leave the existing route's compression default unchanged.
    Public Property Compression As Integer = -1
    Public Property Password As String
    Public Property VolumeBytes As Long
End Class

Public NotInheritable Class ArchivePackDecision
    Public Property Route As ArchivePackRoute
    Public Property Accepted As Boolean
    Public Property Reason As String = ""
End Class

' One policy surface for the Alt+F5 dialog and its job handler (FILEDO-0685).
Public Module ArchivePackRoutes
    Public Function Resolve(options As ArchivePackOptions, sevenZipAvailable As Boolean) As ArchivePackDecision
        If options Is Nothing Then Return Refuse("missing-options")
        Dim format = If(options.Format, "").Trim().TrimStart("."c).ToLowerInvariant()
        If format <> "zip" AndAlso format <> "7z" Then Return Refuse("unsupported-format")
        If options.Compression < -1 OrElse options.Compression > 9 Then Return Refuse("unsupported-compression")
        If options.VolumeBytes < 0 Then Return Refuse("invalid-volume-size")
        If format = "zip" Then
            If options.Compression <> -1 Then Return Refuse("zip-compression-unavailable-on-filedo-route")
            If options.Password IsNot Nothing Then Return Refuse("zip-password-unavailable-on-filedo-route")
            If options.VolumeBytes <> 0 Then Return Refuse("zip-split-unavailable-on-filedo-route")
            Return New ArchivePackDecision() With {.Route = ArchivePackRoute.FileDoZip, .Accepted = True}
        End If
        If Not sevenZipAvailable Then Return Refuse("7zip-unavailable")
        If options.Compression = -1 Then options.Compression = 5
        Return New ArchivePackDecision() With {.Route = ArchivePackRoute.SevenZip, .Accepted = True}
    End Function

    Private Function Refuse(reason As String) As ArchivePackDecision
        Return New ArchivePackDecision() With {.Accepted = False, .Reason = reason}
    End Function
End Module

Public NotInheritable Class SevenZipResult
    Public Property ExitCode As Integer = -1
    Public Property Started As Boolean
    Public Property TimedOut As Boolean
    Public Property Cancelled As Boolean
    Public Property Output As String = ""
    Public Property Errors As String = ""

    Public ReadOnly Property Ok As Boolean
        Get
            Return Started AndAlso Not TimedOut AndAlso Not Cancelled AndAlso ExitCode = 0
        End Get
    End Property

    ' 7-Zip's exit 1: it finished, but something was left out.
    Public ReadOnly Property Warnings As Boolean
        Get
            Return Started AndAlso Not TimedOut AndAlso Not Cancelled AndAlso ExitCode = 1
        End Get
    End Property

    ' The last words 7-Zip said about what went wrong.
    Public ReadOnly Property Problem As String
        Get
            If TimedOut Then Return CommanderText.T("arc.7z.timeout")
            Dim lines = (Errors & vbLf & Output).Split({ControlChars.Lf}, StringSplitOptions.RemoveEmptyEntries).
                Select(Function(l) l.Trim()).Where(Function(l) l.Length > 0).ToList()
            Dim said = String.Join(" ", lines.Skip(Math.Max(0, lines.Count - 3)))
            Return If(said.Length > 0, said, "exit " & ExitCode.ToString(CultureInfo.InvariantCulture))
        End Get
    End Property
End Class

Public Module SevenZip

    ' The key of the owner's chosen copy in the PC part of the settings (ProgramFinder.PinnedNode).
    Public Const PinKey As String = "7zip"

    Public Property Pinned As String
    Public Property ProbeLimit As TimeSpan = TimeSpan.FromSeconds(5)
    Public Property ListLimit As TimeSpan = TimeSpan.FromSeconds(60)
    ' A pack, unpack or test of a big archive; the jobs strip stops it earlier on the owner's word.
    Public Property JobLimit As TimeSpan = TimeSpan.FromHours(24)

    ' Put before every argument list; the self-test's fake 7-Zip is this program with its own switch.
    Private _leading As String() = {}
    Private _found As SevenZipCopy
    Private _resolved As Boolean
    Private ReadOnly _gate As New Object()

    ' Temporary copies for viewing have no line on the jobs strip: they stop with the window.
    Private _copies As New CancellationTokenSource()

    Public ReadOnly Property CopyToken As CancellationToken
        Get
            Return _copies.Token
        End Get
    End Property

    Friend Sub StopCopies()
        Dim running = _copies
        _copies = New CancellationTokenSource()
        running.Cancel()
    End Sub

    ' The copy in use; looked for once, at the first question. Nothing = 7-Zip is not on this PC.
    Public ReadOnly Property Found As SevenZipCopy
        Get
            SyncLock _gate
                If Not _resolved Then
                    _found = Candidates().Select(Function(c) Confirm(c)).FirstOrDefault(Function(c) c IsNot Nothing)
                    _resolved = True
                End If
                Return _found
            End SyncLock
        End Get
    End Property

    ' The self-test's copy; Nothing = as if no 7-Zip were installed.
    Friend Sub Use(exe As String, ParamArray leading As String())
        SyncLock _gate
            _leading = If(leading, New String() {})
            _found = If(exe Is Nothing, Nothing, Confirm(exe))
            _resolved = True
        End SyncLock
    End Sub

    ' Looked for again at the next question (the owner chose another copy, or the self-test ends).
    Friend Sub Reset()
        SyncLock _gate
            _leading = {}
            _found = Nothing
            _resolved = False
        End SyncLock
    End Sub

    ' Where 7z.exe may be: the owner's choice, the install record, the usual folders, the PATH.
    Private Function Candidates() As List(Of String)
        Dim list As New List(Of String)()
        Dim add = Sub(folder As String)
                      If String.IsNullOrWhiteSpace(folder) Then Return
                      Try
                          Dim exe = Path.Combine(folder.Trim().Trim(""""c), "7z.exe")
                          If Path.IsPathFullyQualified(exe) AndAlso File.Exists(exe) AndAlso
                             Not list.Contains(exe, StringComparer.OrdinalIgnoreCase) Then list.Add(exe)
                      Catch
                      End Try
                  End Sub
        If Not String.IsNullOrEmpty(Pinned) AndAlso File.Exists(Pinned) Then list.Add(Pinned)
        For Each registryPlace In {Tuple.Create(RegistryHive.CurrentUser, RegistryView.Default),
                          Tuple.Create(RegistryHive.LocalMachine, RegistryView.Registry64),
                          Tuple.Create(RegistryHive.LocalMachine, RegistryView.Registry32)}
            Try
                Using hive = RegistryKey.OpenBaseKey(registryPlace.Item1, registryPlace.Item2)
                    Using k = hive.OpenSubKey("Software\7-Zip")
                        add(TryCast(k?.GetValue("Path64"), String))
                        add(TryCast(k?.GetValue("Path"), String))
                    End Using
                End Using
            Catch
            End Try
        Next
        For Each variable In {"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"}
            Dim base = Environment.GetEnvironmentVariable(variable)
            If Not String.IsNullOrEmpty(base) Then add(Path.Combine(base, "7-Zip"))
        Next
        For Each folder In If(Environment.GetEnvironmentVariable("PATH"), "").Split(";"c)
            add(folder)
        Next
        Return list
    End Function

    ' A copy is 7-Zip when it says so itself: run without arguments it prints its name and version.
    Private Function Confirm(exe As String) As SevenZipCopy
        Dim answer = Start(exe, _leading, CancellationToken.None, ProbeLimit, Nothing)
        If Not answer.Ok Then Return Nothing
        Dim first = answer.Output.Split({ControlChars.Lf}).Select(Function(l) l.Trim()).FirstOrDefault(Function(l) l.Length > 0)
        If first Is Nothing OrElse Not first.StartsWith("7-Zip", StringComparison.Ordinal) Then Return Nothing
        Dim version = first.Split({" "c}, StringSplitOptions.RemoveEmptyEntries).Skip(1).
            FirstOrDefault(Function(w) w.Length > 0 AndAlso Char.IsDigit(w(0)))
        Return New SevenZipCopy() With {.Path = exe, .Version = If(version, "")}
    End Function

    Public Function Run(args As IEnumerable(Of String), token As CancellationToken, limit As TimeSpan,
                        Optional workingDir As String = Nothing, Optional privateInput As String = Nothing) As SevenZipResult
        Dim copy = Found
        If copy Is Nothing Then Return New SevenZipResult()
        Return Start(copy.Path, _leading.Concat(args), token, limit, workingDir, privateInput)
    End Function

    Private Function Start(exe As String, args As IEnumerable(Of String), token As CancellationToken, limit As TimeSpan,
                           workingDir As String, Optional privateInput As String = Nothing) As SevenZipResult
        Dim result As New SevenZipResult()
        Dim info As New ProcessStartInfo(exe) With {
            .UseShellExecute = False, .CreateNoWindow = True, .RedirectStandardInput = True, .RedirectStandardOutput = True,
            .RedirectStandardError = True, .StandardOutputEncoding = New UTF8Encoding(False),
            .StandardErrorEncoding = New UTF8Encoding(False), .StandardInputEncoding = New UTF8Encoding(False)}
        If Not String.IsNullOrEmpty(workingDir) Then info.WorkingDirectory = workingDir
        For Each a In args
            info.ArgumentList.Add(a)
        Next
        Dim p As Process
        Try
            p = Process.Start(info)
        Catch
            Return result
        End Try
        If p Is Nothing Then Return result
        Using p
            result.Started = True
            ' 7-Zip's prompt is answered through redirected stdin, never through an argument or job text.
            Try
                If privateInput IsNot Nothing Then p.StandardInput.WriteLine(privateInput)
                p.StandardInput.Close()
            Catch
            End Try
            Dim output = p.StandardOutput.ReadToEndAsync()
            Dim errors = p.StandardError.ReadToEndAsync()
            Dim watch = Stopwatch.StartNew()
            Do Until p.WaitForExit(50)
                If token.IsCancellationRequested OrElse watch.Elapsed > limit Then
                    result.Cancelled = token.IsCancellationRequested
                    result.TimedOut = Not result.Cancelled
                    Try
                        p.Kill(True)
                        p.WaitForExit(3000)
                    Catch
                    End Try
                    Return result
                End If
            Loop
            p.WaitForExit()
            result.ExitCode = p.ExitCode
            result.Output = output.Result
            result.Errors = errors.Result
        End Using
        Return result
    End Function

    ' ---- the commands -----------------------------------------------------------------------------

    ' "-p" with no password: an encrypted archive fails at once instead of asking.
    Public Function ListArgs(archive As String) As List(Of String)
        Return New List(Of String) From {"l", "-slt", "-sccUTF-8", "-p", "--", archive}
    End Function

    ' Entries by name from a list file (Nothing = all), whole paths kept, into the target folder.
    Public Function ExtractArgs(archive As String, target As String, listFile As String) As List(Of String)
        Dim args As New List(Of String) From {"x", "-y", "-bso0", "-bsp0", "-sccUTF-8", "-scsUTF-8", "-spd", "-p", "-o" & target, archive}
        If listFile IsNot Nothing Then args.Add("@" & listFile)
        Return args
    End Function

    ' "t" takes a bare "-p" as an empty password and never reads stdin, so it is left out when a password
    ' follows on stdin. "a" is the opposite: its "-p" asks once, and stdin answers.
    Public Function TestArgs(archive As String, Optional passwordOnInput As Boolean = False) As List(Of String)
        Dim args As New List(Of String) From {"t", "-bso0", "-bsp0", "-sccUTF-8"}
        If Not passwordOnInput Then args.Add("-p")
        args.Add("--")
        args.Add(archive)
        Return args
    End Function

    ' 7z at the highest level, as the owner's Total Commander packs.
    Public Function PackArgs(archive As String, listFile As String) As List(Of String)
        Return New List(Of String) From {"a", "-t7z", "-mx=9", "-y", "-bso0", "-bsp0", "-sccUTF-8", "-scsUTF-8", "-spd", archive, "@" & listFile}
    End Function

    Public Function PackArgs(options As ArchivePackOptions, archive As String, listFile As String) As List(Of String)
        If options Is Nothing OrElse Not String.Equals(options.Format, "7z", StringComparison.OrdinalIgnoreCase) Then
            Throw New ArgumentException("The 7-Zip route requires 7z format.", NameOf(options))
        End If
        Dim args As New List(Of String) From {"a", "-t7z", "-mx=" & options.Compression.ToString(CultureInfo.InvariantCulture),
                                               "-y", "-bso0", "-bsp0", "-sccUTF-8", "-scsUTF-8", "-spd"}
        If options.Password IsNot Nothing Then args.Add("-p")
        If options.VolumeBytes > 0 Then args.Add("-v" & options.VolumeBytes.ToString(CultureInfo.InvariantCulture) & "b")
        args.Add(archive)
        args.Add("@" & listFile)
        Return args
    End Function

    Public Function AddArgs(archive As String, listFile As String) As List(Of String)
        Return New List(Of String) From {"a", "-y", "-bso0", "-bsp0", "-sccUTF-8", "-scsUTF-8", "-spd", archive, "@" & listFile}
    End Function

    ' The entries of "l -slt": blocks of "Key = value" after the "----------" line. An entry whose path
    ' would leave the folder it is extracted to is not listed. A gz may store no name: it is the archive's.
    Public Function ParseListing(text As String, archive As String) As List(Of ArchiveEntry)
        Dim list As New List(Of ArchiveEntry)()
        Dim values As New Dictionary(Of String, String)(StringComparer.Ordinal)
        Dim started = False
        Dim flush = Sub()
                        If values.Count = 0 Then Return
                        Dim name As String = Nothing
                        If Not values.TryGetValue("Path", name) AndAlso
                           String.Equals(Path.GetExtension(archive), ".gz", StringComparison.OrdinalIgnoreCase) Then
                            name = Path.GetFileNameWithoutExtension(archive)
                        End If
                        Dim folder As String = Nothing, attributes As String = Nothing, sizeText As String = Nothing, stamp As String = Nothing
                        values.TryGetValue("Folder", folder)
                        values.TryGetValue("Attributes", attributes)
                        values.TryGetValue("Size", sizeText)
                        values.TryGetValue("Modified", stamp)
                        values.Clear()
                        name = If(name, "").Replace("\"c, "/"c).TrimEnd("/"c)
                        While name.StartsWith("./", StringComparison.Ordinal)
                            name = name.Substring(2)
                        End While
                        If name.Length = 0 OrElse name.StartsWith("/", StringComparison.Ordinal) OrElse name.Contains(":"c) OrElse
                           name.Split("/"c).Any(Function(s) s = ".." OrElse s = ".") Then Return
                        Dim size As Long = 0
                        Long.TryParse(sizeText, NumberStyles.Integer, CultureInfo.InvariantCulture, size)
                        Dim modified = DateTime.MinValue
                        If stamp IsNot Nothing AndAlso stamp.Length >= 19 Then
                            DateTime.TryParseExact(stamp.Substring(0, 19), "yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture,
                                                   DateTimeStyles.None, modified)
                        End If
                        list.Add(New ArchiveEntry() With {.Path = name, .Size = size, .Modified = modified,
                                 .IsFolder = folder = "+" OrElse (attributes IsNot Nothing AndAlso attributes.StartsWith("D", StringComparison.Ordinal))})
                    End Sub
        For Each raw In If(text, "").Split({ControlChars.Lf})
            Dim line = raw.TrimEnd(ControlChars.Cr)
            If Not started Then
                started = line = "----------"
                Continue For
            End If
            If line.Length = 0 Then
                flush()
                Continue For
            End If
            Dim at = line.IndexOf(" =", StringComparison.Ordinal)
            If at > 0 Then values(line.Substring(0, at)) = If(line.Length > at + 3, line.Substring(at + 3), "")
        Next
        flush()
        Return list
    End Function

    ' Extracts the named entries (Nothing = all) into the target folder. A gz holds one item whose name
    ' 7-Zip makes up, so it is always taken whole.
    Public Function Extract(archive As String, entries As IEnumerable(Of String), target As String, token As CancellationToken,
                            limit As TimeSpan) As SevenZipResult
        Dim listFile As String = Nothing
        If entries IsNot Nothing AndAlso Not String.Equals(Path.GetExtension(archive), ".gz", StringComparison.OrdinalIgnoreCase) Then
            listFile = NewList(entries.Select(Function(e) e.Replace("/"c, "\"c)))
        End If
        Return Run(ExtractArgs(archive, target, listFile), token, limit)
    End Function

    ' A UTF-8 list file of names, one per line, where CommanderTemp.Sweep finds it after a day.
    Public Function NewList(names As IEnumerable(Of String)) As String
        Dim file = Path.Combine(ArchivePlans.ListFolder, "7z-" & Guid.NewGuid().ToString("N").Substring(0, 8) & ".txt")
        JobPlanner.WriteList(file, names)
        Return file
    End Function
End Module
