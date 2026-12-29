Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Specialized
Imports System.Diagnostics
Imports System.Globalization
Imports System.IO
Imports System.IO.Compression
Imports System.Reflection
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Windows
Imports Microsoft.Win32
Imports Sza.DiagnosticsKit

' Pure .NET 10 WPF diagnostic review/handoff and Sza.DiagnosticsKit report adapter (DIAGNOSTIC-REPORT 0.17).

Public Enum LogArchiveEntryStatus
    Included
    Truncated
    Omitted
    Unreadable
End Enum

Public NotInheritable Class LogArchiveEntryInfo
    Public Property Name As String = ""
    Public Property UncompressedBytes As Long = 0
    Public Property Status As LogArchiveEntryStatus = LogArchiveEntryStatus.Included
    Public Property InZip As Boolean = True
    Public Property Detail As String = ""
End Class

Public NotInheritable Class LogArchivePackage
    Public Property ArchivePath As String = ""
    Public Property FileName As String = ""
    Public Property ByteSize As Long = 0
    Public Property IncludedLogCount As Integer = 0
    Public Property AttachmentCeilingBytes As Long = 0
    Public Property OverAttachmentCeiling As Boolean = False
    Public ReadOnly Property Entries As New List(Of LogArchiveEntryInfo)()
End Class

Public Enum NativeMailOutcome
    Sent
    Cancelled
    Unavailable
End Enum

Public Enum DiagnosticHandoffAction
    Completed
    DiscardedOnCancel
    FallbackWithMailto
    FallbackPathOnly
End Enum

Public Module LogReport

    Public Const AuthorEmail As String = "sza@ukr.net"
    Public Const MailAttachmentCeilingBytes As Long = 20L * 1024L * 1024L
    Public Const MaxPreviewChars As Integer = 16384

    Private Const MaxFiles As Integer = 40
    Private Const MaxFileBytes As Long = 16L * 1024L * 1024L
    Private Const MaxTotalBytes As Long = 20L * 1024L * 1024L
    Private Const ArchiveRetentionDays As Integer = 7
    Private Const CompactedHeadBytes As Long = 1024L * 1024L
    Private Const CompactedTailBytes As Long = 7L * 1024L * 1024L

    Private Const MapiLogonUi As Integer = &H1
    Private Const MapiDialog As Integer = &H8
    Private Const MapiTo As Integer = 1
    Public Const MapiSuccess As Integer = 0
    Public Const MapiUserAbort As Integer = 1
    Public Const MapiNotSupported As Integer = 26
    Private Const AssocFNone As UInteger = 0UI
    Private Const AssocStrExecutable As UInteger = 2UI

    Private ReadOnly LogPatterns As String() = {
        "filedo_win.log",
        "filedo_win.log.1",
        "filedo_win.session-*.log",
        "filedo_win_debug.log",
        "filedo_wpf.session-*.log"
    }

    Private ReadOnly ShellLogPatterns As String() = {
        "filedo_win.log",
        "filedo_win.log.1",
        "filedo_win.session-*.log",
        "filedo_wpf.session-*.log"
    }

    Friend RootsForTest As String() = Nothing
    Friend BudgetForTest As Long = 0
    Friend AttachmentCeilingForTest As Long = 0

    Private NotInheritable Class Candidate
        Public Tag As String = ""
        Public FullPath As String = ""
        Public Length As Long
        Public Modified As DateTime
        Public Skip As String = ""
    End Class

    Private NotInheritable Class SearchRoot
        Public Tag As String = ""
        Public Dir As String = ""
        Public Patterns As String() = Array.Empty(Of String)()
    End Class

    <DllImport("user32.dll")>
    Private Function GetDpiForSystem() As UInteger
    End Function

    <DllImport("MAPI32.DLL", EntryPoint:="MAPISendMailW", CharSet:=CharSet.Unicode, ExactSpelling:=True)>
    Private Function MAPISendMailW(session As IntPtr, uiParam As IntPtr, ByRef message As MapiMessageW,
                                   flags As Integer, reserved As Integer) As Integer
    End Function

    <DllImport("MAPI32.DLL", EntryPoint:="MAPISendMail", CharSet:=CharSet.Ansi, ExactSpelling:=True)>
    Private Function MAPISendMail(session As IntPtr, uiParam As IntPtr, ByRef message As MapiMessage,
                                  flags As Integer, reserved As Integer) As Integer
    End Function

    <DllImport("shlwapi.dll", EntryPoint:="AssocQueryStringW", CharSet:=CharSet.Unicode, ExactSpelling:=True)>
    Private Function AssocQueryStringW(flags As UInteger, assocStr As UInteger,
                                       <MarshalAs(UnmanagedType.LPWStr)> pszAssoc As String,
                                       <MarshalAs(UnmanagedType.LPWStr)> pszExtra As String,
                                       <Out> pszOut As Char(),
                                       ByRef pcchOut As UInteger) As Integer
    End Function

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure MapiRecipDescW
        Public Reserved As Integer
        Public RecipClass As Integer
        <MarshalAs(UnmanagedType.LPWStr)> Public Name As String
        <MarshalAs(UnmanagedType.LPWStr)> Public Address As String
        Public EntryIdSize As Integer
        Public EntryId As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure MapiFileDescW
        Public Reserved As Integer
        Public Flags As Integer
        Public Position As Integer
        <MarshalAs(UnmanagedType.LPWStr)> Public Path As String
        <MarshalAs(UnmanagedType.LPWStr)> Public FileName As String
        Public FileType As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure MapiMessageW
        Public Reserved As Integer
        <MarshalAs(UnmanagedType.LPWStr)> Public Subject As String
        <MarshalAs(UnmanagedType.LPWStr)> Public NoteText As String
        <MarshalAs(UnmanagedType.LPWStr)> Public MessageType As String
        <MarshalAs(UnmanagedType.LPWStr)> Public DateReceived As String
        <MarshalAs(UnmanagedType.LPWStr)> Public ConversationId As String
        Public Flags As Integer
        Public Originator As IntPtr
        Public RecipCount As Integer
        Public Recips As IntPtr
        Public FileCount As Integer
        Public Files As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Ansi)>
    Private Structure MapiRecipDesc
        Public Reserved As Integer
        Public RecipClass As Integer
        <MarshalAs(UnmanagedType.LPStr)> Public Name As String
        <MarshalAs(UnmanagedType.LPStr)> Public Address As String
        Public EntryIdSize As Integer
        Public EntryId As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Ansi)>
    Private Structure MapiFileDesc
        Public Reserved As Integer
        Public Flags As Integer
        Public Position As Integer
        <MarshalAs(UnmanagedType.LPStr)> Public Path As String
        <MarshalAs(UnmanagedType.LPStr)> Public FileName As String
        Public FileType As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Ansi)>
    Private Structure MapiMessage
        Public Reserved As Integer
        <MarshalAs(UnmanagedType.LPStr)> Public Subject As String
        <MarshalAs(UnmanagedType.LPStr)> Public NoteText As String
        <MarshalAs(UnmanagedType.LPStr)> Public MessageType As String
        <MarshalAs(UnmanagedType.LPStr)> Public DateReceived As String
        <MarshalAs(UnmanagedType.LPStr)> Public ConversationId As String
        Public Flags As Integer
        Public Originator As IntPtr
        Public RecipCount As Integer
        Public Recips As IntPtr
        Public FileCount As Integer
        Public Files As IntPtr
    End Structure

    Private Function SearchRoots() As List(Of SearchRoot)
        Dim roots As New List(Of SearchRoot)()
        Dim seen As New List(Of String)()

        Dim add As Action(Of String, String, String()) =
            Sub(tag As String, dir As String, patterns As String())
                If String.IsNullOrEmpty(dir) Then Return
                Dim full As String
                Try
                    full = Path.GetFullPath(dir).TrimEnd(Path.DirectorySeparatorChar)
                Catch
                    Return
                End Try
                For Each s In seen
                    If String.Equals(s, full, StringComparison.OrdinalIgnoreCase) Then Return
                Next
                seen.Add(full)
                roots.Add(New SearchRoot With {.Tag = tag, .Dir = full, .Patterns = patterns})
            End Sub

        add("app", If(RootsForTest Is Nothing, AppFolder(), RootsForTest(0)), LogPatterns)
        Try
            Dim data = If(RootsForTest Is Nothing, ShellLog.GetAppDataDir(), RootsForTest(1))
            add("state", Path.Combine(data, "state"), LogPatterns)
            add("appdata", data, ShellLogPatterns)
        Catch
        End Try
        Return roots
    End Function

    Public Function CountAvailable() As Integer
        Dim n = 0
        For Each c In Collect()
            If c.Skip = "" Then n += 1
        Next
        If RootsForTest Is Nothing AndAlso File.Exists(FileDoDiagnostics.CurrentCrashLogPath()) Then n += 1
        Return n
    End Function

    Private Function Collect() As List(Of Candidate)
        Dim found As New List(Of Candidate)()
        For Each sr As SearchRoot In SearchRoots()
            If Not Directory.Exists(sr.Dir) Then Continue For
            For Each pattern In sr.Patterns
                Dim hits As String()
                Try
                    hits = Directory.GetFiles(sr.Dir, pattern, SearchOption.TopDirectoryOnly)
                Catch
                    Continue For
                End Try
                For Each hit In hits
                    Dim already = found.Any(Function(c) String.Equals(c.FullPath, hit, StringComparison.OrdinalIgnoreCase))
                    If already Then Continue For
                    Try
                        Dim fi As New FileInfo(hit)
                        If (fi.Attributes And FileAttributes.ReparsePoint) <> 0 Then Continue For
                        found.Add(New Candidate With {
                            .Tag = sr.Tag,
                            .FullPath = fi.FullName,
                            .Length = fi.Length,
                            .Modified = fi.LastWriteTime
                        })
                    Catch
                    End Try
                Next
            Next
        Next
        found.Sort(Function(a, b) b.Modified.CompareTo(a.Modified))
        Dim budget = MaxTotalBytes
        Dim kept = 0
        For Each c In found
            If kept >= MaxFiles Then
                c.Skip = "left out: file count cap of " & MaxFiles.ToString(CultureInfo.InvariantCulture) & " reached"
            ElseIf Math.Min(c.Length, MaxFileBytes) > budget Then
                c.Skip = "left out: total payload cap of " & (MaxTotalBytes \ (1024L * 1024L)).ToString(CultureInfo.InvariantCulture) & " MB reached"
            Else
                budget -= Math.Min(c.Length, MaxFileBytes)
                kept += 1
            End If
        Next
        Return found
    End Function

    Public Function BuildArchivePackage(guiLang As String) As LogArchivePackage
        Dim items = Collect()
        Dim hasCrash = File.Exists(FileDoDiagnostics.CurrentCrashLogPath())
        If items.Count = 0 AndAlso Not hasCrash Then Return Nothing
        Return WriteArchivePackage(items, guiLang, Path.Combine(Path.GetTempPath(), "FileDO_Logs"), hasCrash)
    End Function

    Public Function ArchivePackageForTest(sources As IEnumerable(Of String), destination As String) As LogArchivePackage
        Dim items As New List(Of Candidate)()
        For Each srcPath In sources
            Dim fi As New FileInfo(srcPath)
            items.Add(New Candidate With {
                .FullPath = fi.FullName,
                .Length = If(fi.Exists, fi.Length, 0L),
                .Modified = If(fi.Exists, fi.LastWriteTime, DateTime.Now),
                .Tag = "test"
            })
        Next
        Return WriteArchivePackage(items, "en", destination, includeCrashLog:=False)
    End Function

    Public Function EffectiveAttachmentCeiling() As Long
        Return If(AttachmentCeilingForTest > 0, AttachmentCeilingForTest, MailAttachmentCeilingBytes)
    End Function

    Private Function UniqueArchivePath(dir As String) As String
        Dim baseName = ReportArchive.FileName("filedo", Nothing, DateTimeOffset.UtcNow)
        Dim zipPath = Path.Combine(dir, baseName)
        Dim stem = Path.GetFileNameWithoutExtension(baseName)
        Dim n = 2
        While File.Exists(zipPath) AndAlso n < 100
            zipPath = Path.Combine(dir, stem & "-" & n.ToString(CultureInfo.InvariantCulture) & ".zip")
            n += 1
        End While
        Return zipPath
    End Function

    Private Function WriteArchivePackage(items As List(Of Candidate), guiLang As String, dir As String,
                                         includeCrashLog As Boolean) As LogArchivePackage
        Directory.CreateDirectory(dir)
        SweepOldArchives(dir)
        Dim zipPath = UniqueArchivePath(dir)

        Dim plannedLogs = items.FindAll(Function(c) c.Skip = "").Count
        Dim env = EnvironmentSummaryObject(guiLang, plannedLogs)
        Dim archive As New ReportArchive(env, FileDoDiagnostics.Redactor) With {
            .MaxArchiveBytes = If(BudgetForTest > 0, BudgetForTest, MaxTotalBytes),
            .LogLimits = New LogLimits() With {
                .MaxFileBytes = MaxFileBytes,
                .HeadBytes = CompactedHeadBytes,
                .TailBytes = CompactedTailBytes,
                .MaxSourceBytes = MaxFileBytes
            }
        }
        archive.AddDocument("filedo-report.txt", BuildReport(guiLang, items))
        If includeCrashLog Then
            archive.AddCrashLog(FileDoDiagnostics.CurrentCrashLogPath())
        End If
        For Each c In items
            If c.Skip = "" Then archive.AddLog(c.FullPath)
        Next

        Dim result = archive.Write(zipPath)
        Dim pkg As New LogArchivePackage()
        ReadArchiveInventory(result.OutputPath, pkg)
        For Each c In items
            If c.Skip = "" Then Continue For
            pkg.Entries.Add(New LogArchiveEntryInfo With {
                .Name = "(omitted log)",
                .UncompressedBytes = c.Length,
                .Status = LogArchiveEntryStatus.Omitted,
                .InZip = False,
                .Detail = c.Skip
            })
        Next

        Dim ceiling = EffectiveAttachmentCeiling()
        pkg.ArchivePath = result.OutputPath
        pkg.FileName = Path.GetFileName(result.OutputPath)
        pkg.ByteSize = result.ArchiveBytes
        pkg.IncludedLogCount = result.IncludedLogFiles
        pkg.AttachmentCeilingBytes = ceiling
        pkg.OverAttachmentCeiling = (result.ArchiveBytes > ceiling)
        Return pkg
    End Function

    Private Sub ReadArchiveInventory(archivePath As String, pkg As LogArchivePackage)
        Using fs As New FileStream(archivePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Read)
                For Each entry In zip.Entries
                    Dim detail = ""
                    Dim status = ClassifyEntry(entry, detail)
                    pkg.Entries.Add(New LogArchiveEntryInfo With {
                        .Name = entry.FullName,
                        .UncompressedBytes = entry.Length,
                        .Status = status,
                        .InZip = True,
                        .Detail = detail
                    })
                Next
            End Using
        End Using
    End Sub

    Private Function ClassifyEntry(entry As ZipArchiveEntry, ByRef detail As String) As LogArchiveEntryStatus
        detail = ""
        If Not entry.FullName.StartsWith(ReportArchive.LogFolder, StringComparison.OrdinalIgnoreCase) Then
            Return LogArchiveEntryStatus.Included
        End If
        Dim firstChunk = True
        Dim truncated = False
        Dim overlap = ""
        Dim buf(65535) As Char
        Using reader As New StreamReader(entry.Open(), Encoding.UTF8, True)
            While True
                Dim readCount = reader.Read(buf, 0, buf.Length)
                If readCount = 0 Then Exit While
                Dim chunk = overlap & New String(buf, 0, readCount)
                If firstChunk Then
                    firstChunk = False
                    Dim unreadablePrefix = DiagnosticMarkers.Omitted & " | reason=" & DiagnosticMarkers.ReasonUnreadable
                    If chunk.StartsWith(unreadablePrefix, StringComparison.Ordinal) Then
                        detail = "left out: could not be read"
                        Return LogArchiveEntryStatus.Unreadable
                    End If
                    If chunk.StartsWith(DiagnosticMarkers.Omitted, StringComparison.Ordinal) Then
                        detail = "left out: omitted by marker"
                        Return LogArchiveEntryStatus.Omitted
                    End If
                End If
                If Not truncated AndAlso (
                    chunk.IndexOf(DiagnosticMarkers.Compacted, StringComparison.Ordinal) >= 0 OrElse
                    chunk.IndexOf(DiagnosticMarkers.Truncated, StringComparison.Ordinal) >= 0 OrElse
                    chunk.IndexOf(DiagnosticMarkers.RedactionTimeout, StringComparison.Ordinal) >= 0 OrElse
                    chunk.IndexOf("[Diag] LINE OMITTED", StringComparison.Ordinal) >= 0) Then
                    truncated = True
                End If
                overlap = If(chunk.Length > 128, chunk.Substring(chunk.Length - 128), chunk)
            End While
        End Using
        Return If(truncated, LogArchiveEntryStatus.Truncated, LogArchiveEntryStatus.Included)
    End Function

    Public Function SweepOldArchives(dir As String) As Integer
        Dim removed = 0
        Try
            Dim cutoff = DateTime.Now.AddDays(-ArchiveRetentionDays)
            For Each f In Directory.GetFiles(dir, "filedo-logs-*.zip", SearchOption.TopDirectoryOnly)
                Try
                    If File.GetLastWriteTime(f) < cutoff Then
                        File.Delete(f)
                        removed += 1
                    End If
                Catch
                End Try
            Next
        Catch ex As Exception
            ShellLog.Write("send logs: sweep old archives", ex)
        End Try
        Return removed
    End Function

    Private Function BuildReport(guiLang As String, items As List(Of Candidate)) As String
        Dim b As New StringBuilder()
        b.AppendLine("FileDO log report")
        b.AppendLine("=================")
        b.AppendLine()
        b.AppendLine("Collected (local): " & DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture))
        b.AppendLine("Collected (UTC):   " & DateTime.UtcNow.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture))
        b.AppendLine()
        b.AppendLine("GUI:        filedo_win.exe " & BuildStamp())
        b.AppendLine("CLI:        " & CliDescription())
        b.AppendLine("OS:         " & Environment.OSVersion.ToString())
        b.AppendLine("64-bit OS:  " & Environment.Is64BitOperatingSystem.ToString())
        b.AppendLine("64-bit app: " & Environment.Is64BitProcess.ToString())
        b.AppendLine("CLR:        " & Environment.Version.ToString())
        b.AppendLine("UI culture: " & CultureInfo.CurrentUICulture.Name)
        b.AppendLine("GUI lang:   " & guiLang)
        b.AppendLine()
        b.AppendLine("Included files")
        b.AppendLine("--------------")
        Dim index = 0
        For Each c In items
            If c.Skip <> "" Then Continue For
            index += 1
            b.AppendLine("log-" & index.ToString("D2", CultureInfo.InvariantCulture))
            b.AppendLine("    " & c.Length.ToString(CultureInfo.InvariantCulture) & " bytes, modified " &
                         c.Modified.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture))
        Next
        If index = 0 Then b.AppendLine("(none)")

        Dim skipped = False
        For Each c In items
            If c.Skip = "" Then Continue For
            If Not skipped Then
                b.AppendLine()
                b.AppendLine("Skipped files")
                b.AppendLine("-------------")
                skipped = True
            End If
            b.AppendLine("log omitted")
            b.AppendLine("    " & c.Length.ToString(CultureInfo.InvariantCulture) & " bytes - " & c.Skip)
        Next

        b.AppendLine()
        b.AppendLine("This archive was built by the user pressing 'Send logs' in the FileDO GUI.")
        b.AppendLine("It contains sanitized text logs and build facts; history and file lists are excluded.")
        Return b.ToString()
    End Function

    Private Function EnvironmentSummaryObject(guiLang As String, logCount As Integer) As Sza.DiagnosticsKit.EnvironmentSummary
        Dim dpi As UInteger = 96UI
        Try
            dpi = Math.Max(96UI, GetDpiForSystem())
        Catch
            dpi = 96UI
        End Try
        Dim env As New Sza.DiagnosticsKit.EnvironmentSummary(FileDoDiagnostics.Redactor)
        env.Add("app_id", "FileDO")
        env.Add("app_version", BuildStamp())
        env.Add("app_build", BuildStamp())
        env.Add("app_edition", If(PackagingInfo.IsPackaged(), "store", "desktop"))
        env.Add("dpi_scale", (dpi / 96.0).ToString("0.###", CultureInfo.InvariantCulture))
        env.Add("media_backend", "none")
        env.AddUnavailable("backend_stats")
        env.Add("os", Environment.OSVersion.ToString())
        env.Add("os_arch", If(Environment.Is64BitOperatingSystem, "X64", "X86"))
        env.Add("locale", CultureInfo.CurrentUICulture.Name)
        env.Add("ui_language", guiLang)
        env.AddUtc("generated_utc", DateTimeOffset.UtcNow)
        env.Add("logs_total", CLng(logCount))
        env.AddUnavailable("volume_metrics_capability")
        env.Add("catalog_refreshed_utc", "")
        If ShellLog.IsUnavailable Then env.AddSessionLogUnavailable()
        Return env
    End Function

    Public Function EnvironmentSummary(guiLang As String, logCount As Integer) As String
        Return EnvironmentSummaryObject(guiLang, logCount).ToText()
    End Function

    Public Function FormatByteSize(byteCount As Long) As String
        Dim inv = CultureInfo.InvariantCulture
        If byteCount < 1024L Then Return Math.Max(0L, byteCount).ToString(inv) & " B"
        If byteCount < 1024L * 1024L Then Return (byteCount / 1024.0).ToString("0.0", inv) & " KB"
        Return (byteCount / (1024.0 * 1024.0)).ToString("0.00", inv) & " MB"
    End Function

    Public Function ReadEntryPreview(archivePath As String, entryName As String, ByRef truncated As Boolean) As String
        truncated = False
        If String.IsNullOrWhiteSpace(archivePath) OrElse String.IsNullOrWhiteSpace(entryName) Then Return ""
        Using fs As New FileStream(archivePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Read)
                Dim entry = zip.GetEntry(entryName)
                If entry Is Nothing Then Return ""
                Using reader As New StreamReader(entry.Open(), Encoding.UTF8, True)
                    Dim buf(MaxPreviewChars) As Char
                    Dim used = 0
                    While used < buf.Length
                        Dim n = reader.Read(buf, used, buf.Length - used)
                        If n = 0 Then Exit While
                        used += n
                    End While
                    If used > MaxPreviewChars Then
                        truncated = True
                        used = MaxPreviewChars
                    End If
                    Dim raw As New String(buf, 0, used)
                    Return raw.Replace(vbCrLf, vbLf).Replace(vbCr, vbLf).Replace(vbLf, Environment.NewLine)
                End Using
            End Using
        End Using
    End Function

    Public Function DiscardArchive(archivePath As String) As Boolean
        If String.IsNullOrWhiteSpace(archivePath) Then Return False
        Try
            If Not File.Exists(archivePath) Then Return True
            File.Delete(archivePath)
            Return True
        Catch ex As Exception
            ShellLog.Write("send logs: discard temporary archive", ex)
            Return False
        End Try
    End Function

    Public Function OpenArchiveFile(archivePath As String) As Boolean
        If String.IsNullOrWhiteSpace(archivePath) OrElse Not File.Exists(archivePath) Then Return False
        Try
            Process.Start(New ProcessStartInfo(archivePath) With {.UseShellExecute = True})
            Return True
        Catch ex As Exception
            ShellLog.Write("send logs: open archive for inspection", ex)
            Return False
        End Try
    End Function

    Private Function SafeExecutablePath() As String
        Dim p = Environment.ProcessPath
        If Not String.IsNullOrEmpty(p) Then Return p
        Return AppDomain.CurrentDomain.BaseDirectory
    End Function

    Private Function AppFolder() As String
        Try
            Dim dir = Path.GetDirectoryName(SafeExecutablePath())
            If Not String.IsNullOrEmpty(dir) Then Return dir
        Catch
        End Try
        Return AppDomain.CurrentDomain.BaseDirectory
    End Function

    Public Function BuildStamp() As String
        Try
            Dim asm = GetType(LogReport).Assembly
            For Each meta In asm.GetCustomAttributes(Of AssemblyMetadataAttribute)()
                If String.Equals(meta.Key, "BuildStamp", StringComparison.Ordinal) AndAlso
                   Not String.IsNullOrWhiteSpace(meta.Value) AndAlso
                   meta.Value <> "dev" Then
                    Return meta.Value.Trim()
                End If
            Next
            Dim info = asm.GetCustomAttribute(Of AssemblyInformationalVersionAttribute)()
            If info IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(info.InformationalVersion) Then
                Dim tok = info.InformationalVersion.Split("+"c)(0).Trim()
                If tok <> "" AndAlso tok <> "dev" AndAlso tok <> "1.0.0" AndAlso tok <> "0.0.0" Then Return tok
            End If
        Catch
        End Try
        Try
            Dim p = SafeExecutablePath()
            If File.Exists(p) Then Return "dev (" & File.GetLastWriteTime(p).ToString("yyMMddHHmm", CultureInfo.InvariantCulture) & ")"
        Catch
        End Try
        Return "dev"
    End Function

    Private Function CleanVersion(raw As String) As String
        If String.IsNullOrEmpty(raw) Then Return ""
        Dim v = raw.Trim().Split(" "c)(0)
        If v = "" OrElse v = "0.0.0.0" Then Return ""
        Return v
    End Function

    Public Function FormatCliVersion(major As Integer, minor As Integer, build As Integer,
                                     priv As Integer, raw As String) As String
        Dim stamp = CommanderLink.StampOf(major, minor, build, priv)
        If stamp <> "" Then Return stamp
        Return CleanVersion(raw)
    End Function

    Public Function CliVersion(Optional missingText As String = "not next to the GUI (PATH or Store alias)") As String
        Dim exe = CliRunner.LocateCLI()
        If Not Path.IsPathRooted(exe) OrElse Not File.Exists(exe) Then Return missingText
        Try
            Dim info = FileVersionInfo.GetVersionInfo(exe)
            Dim v = FormatCliVersion(info.FileMajorPart, info.FileMinorPart, info.FileBuildPart, info.FilePrivatePart, info.FileVersion)
            If v <> "" Then Return v
            Return File.GetLastWriteTime(exe).ToString("yyMMddHHmm", CultureInfo.InvariantCulture)
        Catch
            Return "(unknown)"
        End Try
    End Function

    Private Function CliDescription() As String
        Dim exe = CliRunner.LocateCLI()
        If Not Path.IsPathRooted(exe) OrElse Not File.Exists(exe) Then
            Return "filedo.exe not found next to the GUI (PATH or Store alias in use)"
        End If
        Try
            Dim fi As New FileInfo(exe)
            Dim v = CleanVersion(FileVersionInfo.GetVersionInfo(exe).FileVersion)
            If v = "" Then v = "no version resource"
            Return "filedo.exe " & v & ", " & fi.Length.ToString(CultureInfo.InvariantCulture) & " bytes, modified " &
                   fi.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss", CultureInfo.InvariantCulture)
        Catch ex As Exception
            Return "filedo.exe found, could not be read (" & ex.GetType().Name & ")"
        End Try
    End Function

    Public Function DecideAfterReview(confirmed As Boolean, nativeOutcome As NativeMailOutcome,
                                      mailHandlerRegistered As Boolean) As DiagnosticHandoffAction
        If Not confirmed Then Return DiagnosticHandoffAction.DiscardedOnCancel
        Select Case nativeOutcome
            Case NativeMailOutcome.Sent : Return DiagnosticHandoffAction.Completed
            Case NativeMailOutcome.Cancelled : Return DiagnosticHandoffAction.DiscardedOnCancel
            Case Else : Return If(mailHandlerRegistered, DiagnosticHandoffAction.FallbackWithMailto, DiagnosticHandoffAction.FallbackPathOnly)
        End Select
    End Function

    Public Function HasMailHandler() As Boolean
        Dim userChoice = ""
        Dim userChoiceExists = False
        Dim openCommand = ""
        Dim mapiClients As New List(Of String)()
        Try
            Using key = Registry.CurrentUser.OpenSubKey("Software\Microsoft\Windows\Shell\Associations\UrlAssociations\mailto\UserChoice", False)
                If key IsNot Nothing Then userChoice = Convert.ToString(key.GetValue("ProgId"), CultureInfo.InvariantCulture)
            End Using
            If Not String.IsNullOrWhiteSpace(userChoice) Then
                Using progKey = Registry.ClassesRoot.OpenSubKey(userChoice.Trim(), False)
                    userChoiceExists = (progKey IsNot Nothing)
                End Using
            End If
        Catch
            userChoiceExists = False
        End Try
        Dim assocExe = QueryMailtoExecutable()
        Try
            Using key = Registry.ClassesRoot.OpenSubKey("mailto\shell\open\command", False)
                If key IsNot Nothing Then openCommand = Convert.ToString(key.GetValue(Nothing), CultureInfo.InvariantCulture)
            End Using
        Catch
            openCommand = ""
        End Try
        Try
            Using key = Registry.LocalMachine.OpenSubKey("SOFTWARE\Clients\Mail", False)
                If key IsNot Nothing Then
                    Dim defClient = Convert.ToString(key.GetValue(Nothing), CultureInfo.InvariantCulture)
                    If Not String.IsNullOrWhiteSpace(defClient) AndAlso Not String.Equals(defClient.Trim(), "PreFirstRun", StringComparison.OrdinalIgnoreCase) Then
                        mapiClients.Add(defClient.Trim())
                    End If
                    For Each subName In key.GetSubKeyNames()
                        Dim trimmed = If(subName, "").Trim()
                        If trimmed = "" OrElse String.Equals(trimmed, "PreFirstRun", StringComparison.OrdinalIgnoreCase) Then Continue For
                        If String.Equals(trimmed, "Hotmail", StringComparison.OrdinalIgnoreCase) AndAlso
                           Not String.Equals(trimmed, If(defClient, "").Trim(), StringComparison.OrdinalIgnoreCase) Then Continue For
                        mapiClients.Add(trimmed)
                    Next
                End If
            End Using
        Catch
            mapiClients.Clear()
        End Try
        If Not String.IsNullOrWhiteSpace(userChoice) AndAlso userChoiceExists Then Return True
        If Not String.IsNullOrWhiteSpace(assocExe) AndAlso File.Exists(assocExe.Trim()) Then Return True
        Dim prog = ExtractProgramFromCommand(openCommand)
        If prog.Length > 0 AndAlso File.Exists(prog) Then Return True
        Return mapiClients.Count > 0
    End Function

    Private Function ExtractProgramFromCommand(command As String) As String
        If String.IsNullOrWhiteSpace(command) Then Return ""
        Dim trimmed = command.Trim()
        Dim prog As String
        If trimmed.StartsWith("""", StringComparison.Ordinal) Then
            Dim closing = trimmed.IndexOf(""""c, 1)
            prog = If(closing > 1, trimmed.Substring(1, closing - 1), trimmed.Substring(1))
        Else
            Dim space = trimmed.IndexOf(" "c)
            prog = If(space > 0, trimmed.Substring(0, space), trimmed)
        End If
        Dim cleaned = prog.Trim()
        If cleaned.Length = 0 Then Return ""
        Try
            Return Environment.ExpandEnvironmentVariables(cleaned)
        Catch
            Return cleaned
        End Try
    End Function

    Private Function QueryMailtoExecutable() As String
        Try
            Dim length As UInteger = 0UI
            Dim hr = AssocQueryStringW(AssocFNone, AssocStrExecutable, "mailto", Nothing, Nothing, length)
            If length = 0UI OrElse (hr <> 0 AndAlso hr <> 1) Then Return ""
            Dim buf(CInt(length) - 1) As Char
            hr = AssocQueryStringW(AssocFNone, AssocStrExecutable, "mailto", Nothing, buf, length)
            If hr <> 0 OrElse length = 0UI Then Return ""
            Dim count = CInt(Math.Min(CLng(length), CLng(buf.Length)))
            Return (New String(buf, 0, count)).TrimEnd(ChrW(0))
        Catch
            Return ""
        End Try
    End Function

    Public Function SendViaSimpleMapi(recipient As String, attachmentPath As String,
                                      subject As String, body As String,
                                      ownerHandle As IntPtr) As NativeMailOutcome
        If String.IsNullOrWhiteSpace(attachmentPath) OrElse Not File.Exists(attachmentPath) Then Return NativeMailOutcome.Unavailable
        Try
            Dim rc = -1
            If TrySendUnicodeMapi(recipient, attachmentPath, subject, body, ownerHandle, rc) Then
                If rc = MapiSuccess Then Return NativeMailOutcome.Sent
                If rc = MapiUserAbort Then Return NativeMailOutcome.Cancelled
                Return NativeMailOutcome.Unavailable
            End If
            If TrySendAnsiMapi(recipient, attachmentPath, subject, body, ownerHandle, rc) Then
                If rc = MapiSuccess Then Return NativeMailOutcome.Sent
                If rc = MapiUserAbort Then Return NativeMailOutcome.Cancelled
                Return NativeMailOutcome.Unavailable
            End If
        Catch ex As Exception
            ShellLog.Write("send logs: Simple MAPI handoff", ex)
        End Try
        Return NativeMailOutcome.Unavailable
    End Function

    Private Function TrySendUnicodeMapi(recipient As String, attachmentPath As String,
                                        subject As String, body As String,
                                        ownerHandle As IntPtr, ByRef returnCode As Integer) As Boolean
        returnCode = -1
        Dim fileDesc As New MapiFileDescW With {.Position = -1, .Path = attachmentPath, .FileName = Path.GetFileName(attachmentPath)}
        Dim recipDesc As New MapiRecipDescW With {.RecipClass = MapiTo, .Name = recipient, .Address = "SMTP:" & recipient}
        Dim filePtr = Marshal.AllocHGlobal(Marshal.SizeOf(Of MapiFileDescW)())
        Dim recipPtr = Marshal.AllocHGlobal(Marshal.SizeOf(Of MapiRecipDescW)())
        Dim fileInit = False
        Dim recipInit = False
        Try
            Marshal.StructureToPtr(fileDesc, filePtr, False) : fileInit = True
            Marshal.StructureToPtr(recipDesc, recipPtr, False) : recipInit = True
            Dim msg As New MapiMessageW With {.Subject = subject, .NoteText = body, .RecipCount = 1, .Recips = recipPtr, .FileCount = 1, .Files = filePtr}
            returnCode = MAPISendMailW(IntPtr.Zero, ownerHandle, msg, MapiLogonUi Or MapiDialog, 0)
            Return returnCode <> MapiNotSupported
        Catch ex As EntryPointNotFoundException
            Return False
        Catch ex As DllNotFoundException
            Return False
        Catch ex As Exception
            ShellLog.Write("send logs: Unicode MAPI", ex)
            Return False
        Finally
            If fileInit Then Marshal.DestroyStructure(Of MapiFileDescW)(filePtr)
            If recipInit Then Marshal.DestroyStructure(Of MapiRecipDescW)(recipPtr)
            Marshal.FreeHGlobal(filePtr)
            Marshal.FreeHGlobal(recipPtr)
        End Try
    End Function

    Private Function TrySendAnsiMapi(recipient As String, attachmentPath As String,
                                     subject As String, body As String,
                                     ownerHandle As IntPtr, ByRef returnCode As Integer) As Boolean
        returnCode = -1
        Dim fileDesc As New MapiFileDesc With {.Position = -1, .Path = attachmentPath, .FileName = Path.GetFileName(attachmentPath)}
        Dim recipDesc As New MapiRecipDesc With {.RecipClass = MapiTo, .Name = recipient, .Address = "SMTP:" & recipient}
        Dim filePtr = Marshal.AllocHGlobal(Marshal.SizeOf(Of MapiFileDesc)())
        Dim recipPtr = Marshal.AllocHGlobal(Marshal.SizeOf(Of MapiRecipDesc)())
        Dim fileInit = False
        Dim recipInit = False
        Try
            Marshal.StructureToPtr(fileDesc, filePtr, False) : fileInit = True
            Marshal.StructureToPtr(recipDesc, recipPtr, False) : recipInit = True
            Dim msg As New MapiMessage With {.Subject = subject, .NoteText = body, .RecipCount = 1, .Recips = recipPtr, .FileCount = 1, .Files = filePtr}
            returnCode = MAPISendMail(IntPtr.Zero, ownerHandle, msg, MapiLogonUi Or MapiDialog, 0)
            Return True
        Catch ex As EntryPointNotFoundException
            Return False
        Catch ex As DllNotFoundException
            Return False
        Catch ex As Exception
            ShellLog.Write("send logs: ANSI MAPI", ex)
            Return False
        Finally
            If fileInit Then Marshal.DestroyStructure(Of MapiFileDesc)(filePtr)
            If recipInit Then Marshal.DestroyStructure(Of MapiRecipDesc)(recipPtr)
            Marshal.FreeHGlobal(filePtr)
            Marshal.FreeHGlobal(recipPtr)
        End Try
    End Function

    Public Sub RevealInExplorer(archivePath As String, problems As List(Of String))
        Try
            Process.Start(New ProcessStartInfo("explorer.exe", "/select,""" & archivePath & """") With {.UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("send logs: explorer", ex)
            problems.Add("logs_problem_explorer")
        End Try
    End Sub

    Public Sub CopyArchiveToClipboard(archivePath As String, problems As List(Of String))
        Try
            Dim files As New StringCollection()
            files.Add(archivePath)
            Clipboard.SetFileDropList(files)
        Catch ex As Exception
            ShellLog.Write("send logs: clipboard file copy", ex)
            problems.Add("logs_problem_clipboard")
        End Try
    End Sub

    Public Sub OpenMailClient(archivePath As String, problems As List(Of String))
        Try
            Dim url = "mailto:" & AuthorEmail & "?subject=" & Uri.EscapeDataString(MailSubject()) &
                      "&body=" & Uri.EscapeDataString(MailBody(archivePath))
            Process.Start(New ProcessStartInfo() With {.FileName = url, .UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("send logs: mail program", ex)
            problems.Add("logs_problem_mail")
        End Try
    End Sub

    Public Function MailSubject() As String
        Return "FileDO logs " & BuildStamp() & " " & DateTime.Now.ToString("yyyyMMdd-HHmmss", CultureInfo.InvariantCulture)
    End Function

    Public Function MapiMailBody() As String
        Dim b As New StringBuilder()
        b.AppendLine("Hello,")
        b.AppendLine()
        b.AppendLine("FileDO logs are attached.")
        b.AppendLine()
        b.AppendLine("1) What I did:")
        b.AppendLine("2) What happened:")
        b.AppendLine("3) What I expected instead:")
        b.AppendLine()
        b.AppendLine("FileDO GUI " & BuildStamp())
        Return b.ToString()
    End Function

    Public Function MailBody(archivePath As String) As String
        Dim b As New StringBuilder()
        b.AppendLine("Hello,")
        b.AppendLine()
        b.AppendLine("FileDO logs are attached.")
        b.AppendLine()
        b.AppendLine("1) What I did:")
        b.AppendLine("2) What happened:")
        b.AppendLine("3) What I expected instead:")
        b.AppendLine()
        b.AppendLine("Attach this file (the archive is already on the clipboard and selected in Explorer):")
        b.AppendLine(Path.GetFileName(If(archivePath, "")))
        b.AppendLine()
        b.AppendLine("FileDO GUI " & BuildStamp())
        Return b.ToString()
    End Function

End Module

Public Module LogSender

    Public Sub Run(ownerHandle As IntPtr)
        Dim title = Localization.T("logs_title")
        If LogReport.CountAvailable() = 0 Then
            WpfShellDialogs.Notice(ownerHandle, title, Localization.T("logs_none"))
            Return
        End If

        Dim pkg As LogArchivePackage = Nothing
        Try
            pkg = LogReport.BuildArchivePackage(ShellSettings.Language())
        Catch ex As Exception
            ShellLog.Write("send logs: building the archive", ex)
            If WpfShellDialogs.Problem(ownerHandle, Localization.Format(Localization.T("logs_error"), Problems.Cause(ex)),
                                       Localization.T("shell_btn_retry"), offerLogs:=False, actionGlyph:="action.retry") Then
                Run(ownerHandle)
            End If
            Return
        End Try

        If pkg Is Nothing OrElse String.IsNullOrEmpty(pkg.ArchivePath) Then
            WpfShellDialogs.Notice(ownerHandle, title, Localization.T("logs_none"))
            Return
        End If

        Dim confirmed = LogArchiveReviewDialogSpec.Show(ownerHandle, pkg) AndAlso Not pkg.OverAttachmentCeiling
        If Not confirmed Then
            LogReport.DiscardArchive(pkg.ArchivePath)
            Return
        End If

        Dim nativeOutcome = LogReport.SendViaSimpleMapi(LogReport.AuthorEmail, pkg.ArchivePath,
                                                        LogReport.MailSubject(), LogReport.MapiMailBody(), ownerHandle)
        Dim handlerPresent = (nativeOutcome = NativeMailOutcome.Unavailable) AndAlso LogReport.HasMailHandler()
        Dim nextStep = LogReport.DecideAfterReview(True, nativeOutcome, handlerPresent)

        Select Case nextStep
            Case DiagnosticHandoffAction.Completed
                Return
            Case DiagnosticHandoffAction.DiscardedOnCancel
                LogReport.DiscardArchive(pkg.ArchivePath)
                Return
            Case DiagnosticHandoffAction.FallbackWithMailto, DiagnosticHandoffAction.FallbackPathOnly
                Dim failedSteps As New List(Of String)()
                LogReport.CopyArchiveToClipboard(pkg.ArchivePath, failedSteps)
                LogReport.RevealInExplorer(pkg.ArchivePath, failedSteps)

                Dim msg As String
                If nextStep = DiagnosticHandoffAction.FallbackWithMailto Then
                    LogReport.OpenMailClient(pkg.ArchivePath, failedSteps)
                    msg = Localization.Format(Localization.T("logs_ready"), pkg.ArchivePath, pkg.IncludedLogCount)
                Else
                    ShellLog.Info("send logs: no mail handler registered; skipped mailto")
                    msg = Localization.Format(Localization.T("logs_no_mail_handler"), pkg.ArchivePath, pkg.IncludedLogCount)
                End If
                If failedSteps.Count > 0 Then
                    msg &= Environment.NewLine & Environment.NewLine & Localization.T("logs_partial")
                    For Each key In failedSteps
                        msg &= Environment.NewLine & Localization.T(key)
                    Next
                End If
                WpfShellDialogs.Notice(ownerHandle, title, msg)
        End Select
    End Sub

End Module
