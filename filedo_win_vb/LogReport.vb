' Packs the diagnostic files FileDO writes on this machine into one zip, presents a pre-send
' review of the redacted archive, and hands it off through the DIAGNOSTIC-REPORT 0.16 desktop
' non-network ladder.
'
' User-initiated only. Nothing in here runs on a timer, at startup, or on a failure path: the
' single entry point is the "Send logs" button. FileDO opens no socket of its own - Simple MAPI
' opens a modal composer with the archive attached, and when MAPI is unavailable the archive file
' goes to the clipboard, Explorer selects it, and mailto: opens only when a mail handler exists.

Imports System.Collections.Specialized
Imports System.IO
Imports System.IO.Compression
Imports System.Runtime.InteropServices
Imports System.Text
Imports Microsoft.Win32

Friend Enum LogArchiveEntryStatus
    Included
    Truncated
    Omitted
    Unreadable
End Enum

Friend NotInheritable Class LogArchiveEntryInfo
    Friend Property Name As String = ""
    Friend Property UncompressedBytes As Long = 0
    Friend Property Status As LogArchiveEntryStatus = LogArchiveEntryStatus.Included
    Friend Property InZip As Boolean = True
    Friend Property Detail As String = ""
End Class

Friend NotInheritable Class LogArchivePackage
    Friend Property ArchivePath As String = ""
    Friend Property FileName As String = ""
    Friend Property ByteSize As Long = 0
    Friend Property IncludedLogCount As Integer = 0
    Friend Property AttachmentCeilingBytes As Long = 0
    Friend Property OverAttachmentCeiling As Boolean = False
    Friend ReadOnly Entries As New List(Of LogArchiveEntryInfo)()
End Class

Friend Enum NativeMailOutcome
    Sent
    Cancelled
    Unavailable
End Enum

Friend Enum DiagnosticHandoffAction
    Completed
    DiscardedOnCancel
    FallbackWithMailto
    FallbackPathOnly
End Enum

Module LogReport

    Public Const AuthorEmail As String = "sza@ukr.net"
    Public Const MailAttachmentCeilingBytes As Long = 20L * 1024L * 1024L
    Friend Const MaxPreviewChars As Integer = 16384

    ' An archive a mail provider rejects is worse than no archive.
    Private Const MaxFiles As Integer = 40
    Private Const MaxFileBytes As Long = 16L * 1024L * 1024L
    Private Const MaxTotalBytes As Long = 20L * 1024L * 1024L

    Private Const MapiLogonUi As Integer = &H1
    Private Const MapiDialog As Integer = &H8
    Private Const MapiTo As Integer = 1
    Public Const MapiSuccess As Integer = 0
    Public Const MapiUserAbort As Integer = 1
    Public Const MapiNotSupported As Integer = 26
    Private Const AssocFNone As UInteger = 0UI
    Private Const AssocStrExecutable As UInteger = 2UI

    ' Only names FileDO itself produces. No wildcards that could sweep in someone else's files.
    ' The check, compare and delete reports and damaged_files.log are not here on purpose: they are
    ' lists of the user's files, which the confirmation promises are excluded, and the sanitizer cannot
    ' tell a relative path from prose (AUD-90-F1).
    Private ReadOnly logPatterns As String() = {
        "filedo_win.log",
        "filedo_win.log.1",
        "filedo_win.session-*.log",
        "filedo_win_debug.log"
    }

    ' In the data folder itself, the shell's own log and its one older generation - nothing else
    ' (the CLI's files live in its state folder).
    Private ReadOnly shellLogPatterns As String() = {"filedo_win.log", "filedo_win.log.1", "filedo_win.session-*.log"}

    ' Send logs leaves no pile behind: an archive this old is gone at the next Send logs (SHELL-05).
    Private Const ArchiveRetentionDays As Integer = 7

    Private Class Candidate
        Public Tag As String            ' short name of the directory it came from
        Public FullPath As String
        Public Length As Long
        Public Modified As DateTime
        Public Skip As String = ""      ' non-empty means it was left out, with this reason
        Public EntryName As String
    End Class

    Private Class SearchRoot
        Public Tag As String
        Public Dir As String
        Public Patterns As String()
    End Class

    ' ---- collection -------------------------------------------------------

    ' The folders that are FileDO's own, and only those (SHELL-05): the state folder the CLI keeps
    ' its files in (%LOCALAPPDATA%\FileDO\state - history, the skip and check lists, the check
    ' state), the shell's log beside it, and the folder the programs run from. The profile root and
    ' %TEMP% are not searched any more: a history.json or check_state.json there can be another
    ' program's, and the report promises "only files FileDO wrote". One level deep on purpose.
    Private Function SearchRoots() As List(Of SearchRoot)
        Dim roots As New List(Of SearchRoot)
        Dim seen As New List(Of String)

        Dim add As Action(Of String, String, String()) =
            Sub(tag As String, dir As String, patterns As String())
                If String.IsNullOrEmpty(dir) Then Return
                Dim full As String
                Try
                    full = Path.GetFullPath(dir).TrimEnd(Path.DirectorySeparatorChar)
                Catch
                    Return
                End Try
                For Each s As String In seen
                    If String.Equals(s, full, StringComparison.OrdinalIgnoreCase) Then Return
                Next
                seen.Add(full)
                roots.Add(New SearchRoot With {.Tag = tag, .Dir = full, .Patterns = patterns})
            End Sub

        add("app", If(RootsForTest Is Nothing, AppFolder(), RootsForTest(0)), logPatterns)
        Try
            Dim data = If(RootsForTest Is Nothing, Runner.GetAppDataDir(), RootsForTest(1))
            add("state", Path.Combine(data, "state"), logPatterns)
            add("appdata", data, shellLogPatterns)
        Catch
        End Try
        Return roots
    End Function

    ' How many files an archive would hold, looked up before the user is asked anything: a question
    ' about an empty archive is a question about nothing (APP-BEHAVIOUR rule 5).
    Public Function CountAvailable() As Integer
        Dim n As Integer = 0
        For Each c As Candidate In Collect()
            If c.Skip = "" Then n += 1
        Next
        Return n
    End Function

    Private Function Collect() As List(Of Candidate)
        Dim found As New List(Of Candidate)

        For Each root As SearchRoot In SearchRoots()
            If Not Directory.Exists(root.Dir) Then Continue For
            For Each pattern As String In root.Patterns
                Dim hits As String()
                Try
                    hits = Directory.GetFiles(root.Dir, pattern, SearchOption.TopDirectoryOnly)
                Catch
                    Continue For
                End Try
                For Each hit As String In hits
                    Dim already As Boolean = False
                    For Each c As Candidate In found
                        If String.Equals(c.FullPath, hit, StringComparison.OrdinalIgnoreCase) Then
                            already = True
                            Exit For
                        End If
                    Next
                    If already Then Continue For
                    Try
                        Dim fi As New FileInfo(hit)
                        If (fi.Attributes And FileAttributes.ReparsePoint) <> 0 Then Continue For
                        found.Add(New Candidate With {
                            .Tag = root.Tag,
                            .FullPath = fi.FullName,
                            .Length = fi.Length,
                            .Modified = fi.LastWriteTime
                        })
                    Catch
                    End Try
                Next
            Next
        Next

        ' Newest first, then apply the caps so the newest evidence is the evidence that survives.
        found.Sort(Function(a, b) b.Modified.CompareTo(a.Modified))

        Dim budget As Long = MaxTotalBytes
        Dim kept As Integer = 0
        For Each c As Candidate In found
            If kept >= MaxFiles Then
                c.Skip = "left out: file count cap of " & MaxFiles.ToString() & " reached"
            ElseIf Math.Min(c.Length, MaxFileBytes) > budget Then
                c.Skip = "left out: total payload cap of " & (MaxTotalBytes \ (1024L * 1024L)).ToString() & " MB reached"
            Else
                budget -= Math.Min(c.Length, MaxFileBytes)
                kept += 1
            End If
        Next

        Return found
    End Function

    ' ---- archive ----------------------------------------------------------

    ''' <summary>
    ''' Builds the archive under %TEMP%\FileDO_Logs. Returns the archive path, or an empty
    ''' string when no FileDO artifact exists on this machine. fileCount reports how many
    ''' collected files ended up inside.
    ''' </summary>
    Public Function BuildArchive(guiLang As String, ByRef fileCount As Integer) As String
        Dim pkg As LogArchivePackage = BuildArchivePackage(guiLang)
        If pkg Is Nothing Then
            fileCount = 0
            Return ""
        End If
        fileCount = pkg.IncludedLogCount
        Return pkg.ArchivePath
    End Function

    ''' <summary>
    ''' Builds the redacted diagnostic archive under %TEMP%\FileDO_Logs and returns its review
    ''' metadata (filename, byte size, entry inventory and ceiling flag), or Nothing when no
    ''' FileDO log exists on this machine (DIAGNOSTIC-REPORT 0.16 invariants 1 and 2).
    ''' </summary>
    Friend Function BuildArchivePackage(guiLang As String) As LogArchivePackage
        Dim items As List(Of Candidate) = Collect()
        If items.Count = 0 Then Return Nothing
        Return WriteArchivePackage(items, guiLang, Path.Combine(Path.GetTempPath(), "FileDO_Logs"))
    End Function

    Friend Function EffectiveAttachmentCeiling() As Long
        Return If(AttachmentCeilingForTest > 0, AttachmentCeilingForTest, MailAttachmentCeilingBytes)
    End Function

    Private Function WriteArchivePackage(items As List(Of Candidate), guiLang As String, dir As String) As LogArchivePackage
        Dim stamp As String = DateTime.Now.ToString("yyyyMMdd-HHmmss")
        Directory.CreateDirectory(dir)
        SweepOldArchives(dir)
        ' Never overwrite an archive the user may be about to attach, even on a second press
        ' inside the same second.
        Dim zipPath As String = Path.Combine(dir, "filedo-logs-" & stamp & ".zip")
        Dim n As Integer = 2
        While File.Exists(zipPath) AndAlso n < 100
            zipPath = Path.Combine(dir, "filedo-logs-" & stamp & "-" & n.ToString() & ".zip")
            n += 1
        End While

        Dim pkg As New LogArchivePackage()
        Dim fileCount As Integer = 0
        Dim unreadableIndices As New HashSet(Of Integer)()

        Using fs As New FileStream(zipPath, FileMode.CreateNew, FileAccess.Write, FileShare.None)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Create)
                Dim remaining As Long = If(BudgetForTest > 0, BudgetForTest, MaxTotalBytes)
                Dim sequence As Integer = 0
                For idx As Integer = 0 To items.Count - 1
                    Dim c As Candidate = items(idx)
                    If c.Skip <> "" Then Continue For
                    Dim candidateName As String = "logs/log-" & (sequence + 1).ToString("D2") & ".txt"
                    Try
                        Dim entryStatus As LogArchiveEntryStatus = LogArchiveEntryStatus.Included
                        Dim writtenBytes As Long = AddFile(zip, c, candidateName, remaining, entryStatus)
                        sequence += 1
                        remaining -= writtenBytes
                        If c.Skip = "" Then fileCount += 1
                        pkg.Entries.Add(New LogArchiveEntryInfo With {
                            .Name = c.EntryName,
                            .UncompressedBytes = writtenBytes,
                            .Status = entryStatus,
                            .InZip = True,
                            .Detail = c.Skip
                        })
                    Catch ex As Exception
                        ' The archive's own manifest, read by the author - never the screen.
                        c.Skip = "left out: could not be read (" & ex.GetType().Name & ")"
                        unreadableIndices.Add(idx)
                        pkg.Entries.Add(New LogArchiveEntryInfo With {
                            .Name = "(unreadable log)",
                            .UncompressedBytes = c.Length,
                            .Status = LogArchiveEntryStatus.Unreadable,
                            .InZip = False,
                            .Detail = c.Skip
                        })
                    End Try
                Next

                For idx As Integer = 0 To items.Count - 1
                    Dim c As Candidate = items(idx)
                    If c.Skip = "" OrElse Not String.IsNullOrEmpty(c.EntryName) OrElse unreadableIndices.Contains(idx) Then Continue For
                    pkg.Entries.Add(New LogArchiveEntryInfo With {
                        .Name = "(omitted log)",
                        .UncompressedBytes = c.Length,
                        .Status = LogArchiveEntryStatus.Omitted,
                        .InZip = False,
                        .Detail = c.Skip
                    })
                Next

                ' The report goes in last so its manifest reflects what actually made it in.
                Dim reportContent As String = BuildReport(guiLang, items)
                Dim utf8NoBom As New UTF8Encoding(False)
                Dim entry As ZipArchiveEntry = zip.CreateEntry("filedo-report.txt", CompressionLevel.Optimal)
                Using sw As New StreamWriter(entry.Open(), utf8NoBom)
                    sw.Write(reportContent)
                End Using
                pkg.Entries.Add(New LogArchiveEntryInfo With {
                    .Name = "filedo-report.txt",
                    .UncompressedBytes = utf8NoBom.GetByteCount(reportContent),
                    .Status = LogArchiveEntryStatus.Included,
                    .InZip = True
                })

                Dim envContent As String = EnvironmentSummary(guiLang, fileCount)
                Dim envEntry As ZipArchiveEntry = zip.CreateEntry("environment.txt", CompressionLevel.Optimal)
                Using sw As New StreamWriter(envEntry.Open(), utf8NoBom)
                    sw.Write(envContent)
                End Using
                pkg.Entries.Add(New LogArchiveEntryInfo With {
                    .Name = "environment.txt",
                    .UncompressedBytes = utf8NoBom.GetByteCount(envContent),
                    .Status = LogArchiveEntryStatus.Included,
                    .InZip = True
                })
            End Using
        End Using

        Dim ceiling As Long = EffectiveAttachmentCeiling()
        Dim zipSize As Long = New FileInfo(zipPath).Length
        pkg.ArchivePath = zipPath
        pkg.FileName = Path.GetFileName(zipPath)
        pkg.ByteSize = zipSize
        pkg.IncludedLogCount = fileCount
        pkg.AttachmentCeilingBytes = ceiling
        pkg.OverAttachmentCeiling = (zipSize > ceiling)
        Return pkg
    End Function

    ' The archives an earlier Send logs left, older than a week. Only this program's own names.
    Friend Function SweepOldArchives(dir As String) As Integer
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

    Private Function AddFile(zip As ZipArchive, c As Candidate, targetEntryName As String, remaining As Long,
                             ByRef entryStatus As LogArchiveEntryStatus) As Long
        ' Open the source before creating the zip entry so an unreadable file leaves no empty entry behind.
        Using src As New FileStream(c.FullPath, FileMode.Open, FileAccess.Read,
                                    FileShare.ReadWrite Or FileShare.Delete)
            c.EntryName = targetEntryName
            ' Report file names can themselves contain user paths. Entry names are generated.
            Dim entry As ZipArchiveEntry = zip.CreateEntry(c.EntryName, CompressionLevel.Optimal)

            ' The zip format cannot store a year before 1980, and a log may still be open for
            ' writing, so read it as permissively as possible.
            If c.Modified.Year >= 1980 Then entry.LastWriteTime = New DateTimeOffset(c.Modified)

            ' Read a bounded snapshot before sanitizing: a concurrent writer cannot exhaust RAM.
            Dim length = src.Length
            If length > MaxFileBytes Then
                ' A truncated tail could start inside a private-key block. Do not export fragments.
                ' The marker is the one DIAGNOSTIC-REPORT 0.12 section 8 C names.
                entryStatus = LogArchiveEntryStatus.Omitted
                Dim marker = "[Diag] LOG OMITTED | reason=oversized_untrusted | source_bytes=" &
                    length.ToString(System.Globalization.CultureInfo.InvariantCulture) & Environment.NewLine
                Using dst As New StreamWriter(entry.Open(), New UTF8Encoding(False))
                    dst.Write(marker)
                End Using
                Return Encoding.UTF8.GetByteCount(marker)
            End If
            Dim bytes(CInt(Math.Min(length, MaxFileBytes)) - 1) As Byte
            Dim used As Integer = 0
            While used < bytes.Length
                Dim wanted = bytes.Length - used
                Dim n = src.Read(bytes, used, wanted)
                If n = 0 Then Exit While
                used += n
            End While
            Dim sanitized = DiagnosticText.Sanitize(Encoding.UTF8.GetString(bytes, 0, used))
            Dim encoded = Encoding.UTF8.GetBytes(sanitized)
            If encoded.LongLength > remaining Then
                ' Redaction can expand a short log past what the budget has left. The whole log is
                ' left out, with the archive_cap marker in its place (DIAGNOSTIC-REPORT 0.15 item 1).
                c.Skip = "left out: archive budget reached"
                entryStatus = LogArchiveEntryStatus.Omitted
                sanitized = "[Diag] LOG OMITTED | reason=archive_cap | source_bytes=" &
                    used.ToString(System.Globalization.CultureInfo.InvariantCulture) & Environment.NewLine
                encoded = Encoding.UTF8.GetBytes(sanitized)
            ElseIf sanitized.IndexOf("[Diag] LOG COMPACTED", StringComparison.Ordinal) >= 0 OrElse
                   sanitized.IndexOf("[Diag] LOG TRUNCATED", StringComparison.Ordinal) >= 0 OrElse
                   sanitized.IndexOf("[Diag] LINE OMITTED", StringComparison.Ordinal) >= 0 OrElse
                   sanitized.IndexOf("[Diag] PATH REDACTION TIMEOUT", StringComparison.Ordinal) >= 0 Then
                entryStatus = LogArchiveEntryStatus.Truncated
            Else
                entryStatus = LogArchiveEntryStatus.Included
            End If
            Using dst As New StreamWriter(entry.Open(), New UTF8Encoding(False))
                dst.Write(sanitized)
            End Using
            Return encoded.LongLength
        End Using
    End Function

    Private Function BuildReport(guiLang As String, items As List(Of Candidate)) As String
        Dim b As New StringBuilder()
        b.AppendLine("FileDO log report")
        b.AppendLine("=================")
        b.AppendLine()
        b.AppendLine("Collected (local): " & DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss"))
        b.AppendLine("Collected (UTC):   " & DateTime.UtcNow.ToString("yyyy-MM-dd HH:mm:ss"))
        b.AppendLine()
        b.AppendLine("GUI:        filedo_win.exe " & BuildStamp())
        b.AppendLine("CLI:        " & CliDescription())
        b.AppendLine("OS:         " & Environment.OSVersion.ToString())
        b.AppendLine("64-bit OS:  " & Environment.Is64BitOperatingSystem.ToString())
        b.AppendLine("64-bit app: " & Environment.Is64BitProcess.ToString())
        b.AppendLine("CLR:        " & Environment.Version.ToString())
        b.AppendLine("UI culture: " & System.Globalization.CultureInfo.CurrentUICulture.Name)
        b.AppendLine("GUI lang:   " & guiLang)
        b.AppendLine()
        b.AppendLine("Included files")
        b.AppendLine("--------------")
        Dim any As Boolean = False
        For Each c As Candidate In items
            If c.Skip <> "" Then Continue For
            any = True
            b.AppendLine(c.EntryName)
            b.AppendLine("    " & c.Length.ToString() & " bytes, modified " &
                         c.Modified.ToString("yyyy-MM-dd HH:mm:ss"))
        Next
        If Not any Then b.AppendLine("(none)")

        Dim skipped As Boolean = False
        For Each c As Candidate In items
            If c.Skip = "" Then Continue For
            If Not skipped Then
                b.AppendLine()
                b.AppendLine("Skipped files")
                b.AppendLine("-------------")
                skipped = True
            End If
            b.AppendLine("log omitted")
            b.AppendLine("    " & c.Length.ToString() & " bytes - " & c.Skip)
        Next

        b.AppendLine()
        b.AppendLine("This archive was built by the user pressing 'Send logs' in the FileDO GUI.")
        b.AppendLine("It contains sanitized text logs and build facts; history and file lists are excluded.")
        Return DiagnosticText.Sanitize(b.ToString())
    End Function

    Friend Function EnvironmentSummary(guiLang As String, logCount As Integer) As String
        Dim b As New StringBuilder()
        b.AppendLine("schemaVersion=1")
        b.AppendLine("app_id=FileDO")
        b.AppendLine("app_version=" & BuildStamp())
        b.AppendLine("app_build=" & BuildStamp())
        b.AppendLine("app_edition=" & If(Packaging.IsPackaged(), "store", "desktop"))
        Using graphics = System.Drawing.Graphics.FromHwnd(IntPtr.Zero)
            b.AppendLine("dpi_scale=" & (graphics.DpiX / 96.0).ToString("0.###", Globalization.CultureInfo.InvariantCulture))
        End Using
        b.AppendLine("media_backend=none")
        b.AppendLine("backend_stats=unavailable")
        b.AppendLine("os=" & Environment.OSVersion.ToString())
        b.AppendLine("os_arch=" & If(Environment.Is64BitOperatingSystem, "X64", "X86"))
        b.AppendLine("locale=" & Globalization.CultureInfo.CurrentUICulture.Name)
        b.AppendLine("ui_language=" & guiLang)
        b.AppendLine("generated_utc=" & DateTime.UtcNow.ToString("o", Globalization.CultureInfo.InvariantCulture))
        b.AppendLine("logs_total=" & logCount.ToString())
        ' Media-library metrics do not exist in this product (DIAGNOSTIC-REPORT 0.15 item 3: omit absent families).
        b.AppendLine("volume_metrics_capability=unavailable")
        b.AppendLine("catalog_refreshed_utc=")
        Return DiagnosticText.Sanitize(b.ToString())
    End Function

    ' The self-test points the search at folders of its own - {the program folder, the data folder} -
    ' so a row never reads, or packs, the machine's real logs.
    Friend RootsForTest As String() = Nothing

    ' The self-test lowers the archive budget to reach the archive_cap path without writing 20 MB. Zero is the real budget.
    Friend BudgetForTest As Long = 0

    ' The self-test lowers the mail-attachment ceiling to exercise the over-ceiling guard without writing 20 MB.
    Friend AttachmentCeilingForTest As Long = 0

    Friend Function ArchiveCollectedForTest(destination As String, ByRef fileCount As Integer) As String
        Dim pkg As LogArchivePackage = WriteArchivePackage(Collect(), "en", destination)
        fileCount = pkg.IncludedLogCount
        Return pkg.ArchivePath
    End Function

    Friend Function ArchiveForTest(source As String, destination As String) As String
        Return ArchivePackageForTest(New String() {source}, destination).ArchivePath
    End Function

    Friend Function ArchivePackageForTest(sources As IEnumerable(Of String), destination As String) As LogArchivePackage
        Dim items As New List(Of Candidate)()
        For Each srcPath As String In sources
            Dim fi As New FileInfo(srcPath)
            items.Add(New Candidate With {
                .FullPath = fi.FullName,
                .Length = If(fi.Exists, fi.Length, 0L),
                .Modified = If(fi.Exists, fi.LastWriteTime, DateTime.Now),
                .Tag = "test"
            })
        Next
        Return WriteArchivePackage(items, "en", destination)
    End Function

    ' ---- pre-send inspection helpers --------------------------------------

    Friend Function FormatByteSize(byteCount As Long) As String
        Dim inv = System.Globalization.CultureInfo.InvariantCulture
        If byteCount < 1024L Then
            Return Math.Max(0L, byteCount).ToString(inv) & " B"
        End If
        If byteCount < 1024L * 1024L Then
            Return (byteCount / 1024.0).ToString("0.0", inv) & " KB"
        End If
        Return (byteCount / (1024.0 * 1024.0)).ToString("0.00", inv) & " MB"
    End Function

    ''' <summary>
    ''' Reads a bounded preview from an entry inside the finished redacted zip archive
    ''' (DIAGNOSTIC-REPORT 0.16 invariant 1: preview never reads raw unredacted sources).
    ''' </summary>
    Friend Function ReadEntryPreview(archivePath As String, entryName As String, ByRef truncated As Boolean) As String
        truncated = False
        If String.IsNullOrWhiteSpace(archivePath) OrElse String.IsNullOrWhiteSpace(entryName) Then Return ""
        Using fs As New FileStream(archivePath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite Or FileShare.Delete)
            Using zip As New ZipArchive(fs, ZipArchiveMode.Read)
                Dim entry As ZipArchiveEntry = zip.GetEntry(entryName)
                If entry Is Nothing Then Return ""
                Using reader As New StreamReader(entry.Open(), Encoding.UTF8, True)
                    Dim buf(MaxPreviewChars) As Char
                    Dim used As Integer = 0
                    While used < buf.Length
                        Dim n As Integer = reader.Read(buf, used, buf.Length - used)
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

    ''' <summary>
    ''' Deletes a temporary generated archive on review cancel or composer abort
    ''' (DIAGNOSTIC-REPORT 0.16 invariant 4). Best-effort, never throws.
    ''' </summary>
    Friend Function DiscardArchive(archivePath As String) As Boolean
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

    ''' <summary>
    ''' Opens the archive locally in its default Windows handler (Explorer's zip viewer) for inspection.
    ''' </summary>
    Friend Function OpenArchiveFile(archivePath As String) As Boolean
        If String.IsNullOrWhiteSpace(archivePath) OrElse Not File.Exists(archivePath) Then Return False
        Try
            Process.Start(New ProcessStartInfo(archivePath) With {.UseShellExecute = True})
            Return True
        Catch ex As Exception
            ShellLog.Write("send logs: open archive for inspection", ex)
            Return False
        End Try
    End Function

    ' ---- identity ---------------------------------------------------------

    ' The GUI's own file and folder, taken from this assembly rather than from
    ' Application.ExecutablePath so the answer is the same however the code is hosted.
    Private Function SafeExecutablePath() As String
        Try
            Dim loc As String = Reflection.Assembly.GetExecutingAssembly().Location
            If Not String.IsNullOrEmpty(loc) Then Return loc
        Catch
        End Try
        Try
            Return Application.ExecutablePath
        Catch
        End Try
        Return "(unknown)"
    End Function

    Private Function AppFolder() As String
        Try
            Dim dir As String = Path.GetDirectoryName(SafeExecutablePath())
            If Not String.IsNullOrEmpty(dir) Then Return dir
        Catch
        End Try
        Try
            Return Application.StartupPath
        Catch
            Return ""
        End Try
    End Function

    ''' <summary>
    ''' The GUI's build identity: the release stamp build.ps1 compiled in (BuildVersion.Stamp, the
    ''' same yyMMddHHmm the CLI and the tag carry). The PE version is not it - it is the stamp
    ''' remapped into four 16-bit fields, and an MSIX build may carry 0.0.0.0 there (SHELL-14). A
    ''' local build has no stamp and says so: "dev", with the time the exe was written.
    ''' </summary>
    Public Function BuildStamp() As String
        Dim stamp As String = FileDOGUI.BuildVersion.Stamp
        If Not String.IsNullOrEmpty(stamp) AndAlso stamp <> "dev" Then Return stamp
        Try
            Return "dev (" & File.GetLastWriteTime(SafeExecutablePath()).ToString("yyMMddHHmm") & ")"
        Catch
            Return "dev"
        End Try
    End Function

    ' A version resource carries trailing prose on some builds ("1.2.3 (WinBuild..)"), and the
    ' stamp lands in a mail subject - keep the first token only, and treat a placeholder as absent.
    Private Function CleanVersion(raw As String) As String
        If String.IsNullOrEmpty(raw) Then Return ""
        Dim v As String = raw.Trim().Split(" "c)(0)
        If v = "" OrElse v = "0.0.0.0" Then Return ""
        Return v
    End Function

    ''' <summary>
    ''' Short CLI identity for the About window: the version if the binary carries one, else its
    ''' build stamp, else a plain statement that it is not sitting next to the GUI.
    ''' </summary>
    ''' <param name="missingText">What to say when filedo.exe is not there. The log archive is an
    ''' English artifact and takes the default; a window is read by the user and passes its own
    ''' translated string.</param>
    Public Function CliVersion(Optional missingText As String = "not next to the GUI (PATH or Store alias)") As String
        Dim dir As String = AppFolder()
        If dir = "" Then Return "(unknown)"
        Dim exe As String = Path.Combine(dir, "filedo.exe")
        If Not File.Exists(exe) Then Return missingText
        Try
            Dim v As String = CleanVersion(FileVersionInfo.GetVersionInfo(exe).FileVersion)
            If v <> "" Then Return v
            Return File.GetLastWriteTime(exe).ToString("yyMMddHHmm")
        Catch
            Return "(unknown)"
        End Try
    End Function

    Private Function CliDescription() As String
        Dim dir As String = AppFolder()
        If dir = "" Then Return "(unknown)"
        Dim exe As String = Path.Combine(dir, "filedo.exe")
        If Not File.Exists(exe) Then Return "filedo.exe not found next to the GUI (PATH or Store alias in use)"
        Try
            Dim fi As New FileInfo(exe)
            Dim v As String = CleanVersion(FileVersionInfo.GetVersionInfo(exe).FileVersion)
            If v = "" Then v = "no version resource"
            Return "filedo.exe " & v & ", " & fi.Length.ToString() & " bytes, modified " &
                   fi.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss")
        Catch ex As Exception
            ' The archive's report, read by the author - never the screen.
            Return "filedo.exe found, could not be read (" & ex.GetType().Name & ")"
        End Try
    End Function

    ' ---- hand-off (DIAGNOSTIC-REPORT 0.16 invariants 3 and 4) -------------

    Friend Delegate Function MapiTrySendDelegate(recipient As String, attachmentPath As String,
                                                 subject As String, body As String,
                                                 ownerHandle As IntPtr, ByRef returnCode As Integer) As Boolean

    Friend Function ClassifyMapiResult(returnCode As Integer) As NativeMailOutcome
        If returnCode = MapiSuccess Then Return NativeMailOutcome.Sent
        If returnCode = MapiUserAbort Then Return NativeMailOutcome.Cancelled
        Return NativeMailOutcome.Unavailable
    End Function

    Friend Function DecideAfterReview(confirmed As Boolean, nativeOutcome As NativeMailOutcome,
                                      mailHandlerRegistered As Boolean) As DiagnosticHandoffAction
        If Not confirmed Then Return DiagnosticHandoffAction.DiscardedOnCancel
        Select Case nativeOutcome
            Case NativeMailOutcome.Sent
                Return DiagnosticHandoffAction.Completed
            Case NativeMailOutcome.Cancelled
                Return DiagnosticHandoffAction.DiscardedOnCancel
            Case Else
                Return If(mailHandlerRegistered,
                          DiagnosticHandoffAction.FallbackWithMailto,
                          DiagnosticHandoffAction.FallbackPathOnly)
        End Select
    End Function

    ''' <summary>
    ''' Pure check whether Windows has a usable mail handler from association and registry facts.
    ''' </summary>
    Friend Function IsMailHandlerRegistered(userChoiceProgId As String,
                                            userChoiceProgIdExists As Boolean,
                                            assocExecutable As String,
                                            openCommand As String,
                                            mapiClientNames As IEnumerable(Of String),
                                            fileExists As Func(Of String, Boolean)) As Boolean
        If Not String.IsNullOrWhiteSpace(userChoiceProgId) AndAlso userChoiceProgIdExists Then
            Return True
        End If
        If Not String.IsNullOrWhiteSpace(assocExecutable) AndAlso
           fileExists IsNot Nothing AndAlso fileExists(assocExecutable.Trim()) Then
            Return True
        End If
        Dim program As String = ExtractProgramFromCommand(openCommand)
        If program.Length > 0 AndAlso fileExists IsNot Nothing AndAlso fileExists(program) Then
            Return True
        End If
        If mapiClientNames IsNot Nothing Then
            For Each clientName As String In mapiClientNames
                If Not String.IsNullOrWhiteSpace(clientName) Then Return True
            Next
        End If
        Return False
    End Function

    Friend Function ExtractProgramFromCommand(command As String) As String
        If String.IsNullOrWhiteSpace(command) Then Return ""
        Dim trimmed As String = command.Trim()
        Dim program As String
        If trimmed.StartsWith("""", StringComparison.Ordinal) Then
            Dim closing As Integer = trimmed.IndexOf(""""c, 1)
            program = If(closing > 1, trimmed.Substring(1, closing - 1), trimmed.Substring(1))
        Else
            Dim space As Integer = trimmed.IndexOf(" "c)
            program = If(space > 0, trimmed.Substring(0, space), trimmed)
        End If
        Dim cleaned As String = program.Trim()
        If cleaned.Length = 0 Then Return ""
        Try
            Return Environment.ExpandEnvironmentVariables(cleaned)
        Catch
            Return cleaned
        End Try
    End Function

    ''' <summary>
    ''' Live Windows check whether a mailto or MAPI mail client is registered (DIAGNOSTIC-REPORT 0.16 inv. 3).
    ''' Ignores built-in Windows PreFirstRun and unselected legacy Hotmail stubs so machines without a mail
    ''' program skip blind mailto: instead of raising an OS chooser dialog.
    ''' </summary>
    Public Function HasMailHandler() As Boolean
        Dim userChoice As String = ""
        Dim userChoiceExists As Boolean = False
        Dim openCommand As String = ""
        Dim mapiClients As New List(Of String)()

        Try
            Using key As RegistryKey = Registry.CurrentUser.OpenSubKey(
                "Software\Microsoft\Windows\Shell\Associations\UrlAssociations\mailto\UserChoice", False)
                If key IsNot Nothing Then
                    userChoice = Convert.ToString(key.GetValue("ProgId"))
                End If
            End Using
            If Not String.IsNullOrWhiteSpace(userChoice) Then
                Using progKey As RegistryKey = Registry.ClassesRoot.OpenSubKey(userChoice.Trim(), False)
                    userChoiceExists = (progKey IsNot Nothing)
                End Using
            End If
        Catch
            userChoiceExists = False
        End Try

        Dim assocExe As String = QueryMailtoExecutable()

        Try
            Using key As RegistryKey = Registry.ClassesRoot.OpenSubKey("mailto\shell\open\command", False)
                If key IsNot Nothing Then
                    openCommand = Convert.ToString(key.GetValue(Nothing))
                End If
            End Using
        Catch
            openCommand = ""
        End Try

        Try
            Using key As RegistryKey = Registry.LocalMachine.OpenSubKey("SOFTWARE\Clients\Mail", False)
                If key IsNot Nothing Then
                    Dim defaultClient As String = Convert.ToString(key.GetValue(Nothing))
                    If Not String.IsNullOrWhiteSpace(defaultClient) AndAlso
                       Not String.Equals(defaultClient.Trim(), "PreFirstRun", StringComparison.OrdinalIgnoreCase) Then
                        mapiClients.Add(defaultClient.Trim())
                    End If
                    For Each subName As String In key.GetSubKeyNames()
                        If String.IsNullOrWhiteSpace(subName) Then Continue For
                        Dim trimmedSub As String = subName.Trim()
                        If String.Equals(trimmedSub, "PreFirstRun", StringComparison.OrdinalIgnoreCase) Then Continue For
                        If String.Equals(trimmedSub, "Hotmail", StringComparison.OrdinalIgnoreCase) AndAlso
                           Not String.Equals(trimmedSub, If(defaultClient, "").Trim(), StringComparison.OrdinalIgnoreCase) Then
                            Continue For
                        End If
                        mapiClients.Add(trimmedSub)
                    Next
                End If
            End Using
        Catch
            mapiClients.Clear()
        End Try

        Try
            Return IsMailHandlerRegistered(userChoice, userChoiceExists, assocExe, openCommand,
                                           mapiClients, Function(p) File.Exists(p))
        Catch
            Return False
        End Try
    End Function

    Private Function QueryMailtoExecutable() As String
        Try
            Dim length As UInteger = 0UI
            Dim hr As Integer = AssocQueryStringW(AssocFNone, AssocStrExecutable, "mailto", Nothing, Nothing, length)
            If length = 0UI OrElse (hr <> 0 AndAlso hr <> 1) Then Return ""
            Dim buf(CInt(length) - 1) As Char
            hr = AssocQueryStringW(AssocFNone, AssocStrExecutable, "mailto", Nothing, buf, length)
            If hr <> 0 OrElse length = 0UI Then Return ""
            Dim count As Integer = CInt(Math.Min(CLng(length), CLng(buf.Length)))
            Return (New String(buf, 0, count)).TrimEnd(ChrW(0))
        Catch
            Return ""
        End Try
    End Function

    ''' <summary>
    ''' Opens the default Simple MAPI mail composer modal to ownerHandle with attachmentPath attached
    ''' and recipient addressed (Unicode MAPISendMailW first, ANSI MAPISendMail fallback). Never throws.
    ''' </summary>
    Friend Function SendViaSimpleMapi(recipient As String, attachmentPath As String,
                                      subject As String, body As String,
                                      ownerHandle As IntPtr) As NativeMailOutcome
        Return SendViaSimpleMapiCore(recipient, attachmentPath, subject, body, ownerHandle,
                                     AddressOf TrySendUnicodeMapi, AddressOf TrySendAnsiMapi)
    End Function

    Friend Function SendViaSimpleMapiCore(recipient As String, attachmentPath As String,
                                          subject As String, body As String,
                                          ownerHandle As IntPtr,
                                          unicodeSender As MapiTrySendDelegate,
                                          ansiSender As MapiTrySendDelegate) As NativeMailOutcome
        If String.IsNullOrWhiteSpace(attachmentPath) OrElse Not File.Exists(attachmentPath) Then
            Return NativeMailOutcome.Unavailable
        End If
        Try
            Dim rc As Integer = -1
            If unicodeSender IsNot Nothing AndAlso
               unicodeSender(recipient, attachmentPath, subject, body, ownerHandle, rc) Then
                Return ClassifyMapiResult(rc)
            End If
            If ansiSender IsNot Nothing AndAlso
               ansiSender(recipient, attachmentPath, subject, body, ownerHandle, rc) Then
                Return ClassifyMapiResult(rc)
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
        Dim fileDesc As New MapiFileDescW With {
            .Position = -1,
            .Path = attachmentPath,
            .FileName = Path.GetFileName(attachmentPath)
        }
        Dim recipDesc As New MapiRecipDescW With {
            .RecipClass = MapiTo,
            .Name = recipient,
            .Address = "SMTP:" & recipient
        }
        Dim filePtr As IntPtr = Marshal.AllocHGlobal(Marshal.SizeOf(GetType(MapiFileDescW)))
        Dim recipPtr As IntPtr = Marshal.AllocHGlobal(Marshal.SizeOf(GetType(MapiRecipDescW)))
        Dim fileInit As Boolean = False
        Dim recipInit As Boolean = False
        Try
            Marshal.StructureToPtr(fileDesc, filePtr, False)
            fileInit = True
            Marshal.StructureToPtr(recipDesc, recipPtr, False)
            recipInit = True
            Dim msg As New MapiMessageW With {
                .Subject = subject,
                .NoteText = body,
                .RecipCount = 1,
                .Recips = recipPtr,
                .FileCount = 1,
                .Files = filePtr
            }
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
            Try
                If fileInit Then Marshal.DestroyStructure(filePtr, GetType(MapiFileDescW))
            Catch
            End Try
            Try
                If recipInit Then Marshal.DestroyStructure(recipPtr, GetType(MapiRecipDescW))
            Catch
            End Try
            Marshal.FreeHGlobal(filePtr)
            Marshal.FreeHGlobal(recipPtr)
        End Try
    End Function

    Private Function TrySendAnsiMapi(recipient As String, attachmentPath As String,
                                     subject As String, body As String,
                                     ownerHandle As IntPtr, ByRef returnCode As Integer) As Boolean
        returnCode = -1
        Dim fileDesc As New MapiFileDesc With {
            .Position = -1,
            .Path = attachmentPath,
            .FileName = Path.GetFileName(attachmentPath)
        }
        Dim recipDesc As New MapiRecipDesc With {
            .RecipClass = MapiTo,
            .Name = recipient,
            .Address = "SMTP:" & recipient
        }
        Dim filePtr As IntPtr = Marshal.AllocHGlobal(Marshal.SizeOf(GetType(MapiFileDesc)))
        Dim recipPtr As IntPtr = Marshal.AllocHGlobal(Marshal.SizeOf(GetType(MapiRecipDesc)))
        Dim fileInit As Boolean = False
        Dim recipInit As Boolean = False
        Try
            Marshal.StructureToPtr(fileDesc, filePtr, False)
            fileInit = True
            Marshal.StructureToPtr(recipDesc, recipPtr, False)
            recipInit = True
            Dim msg As New MapiMessage With {
                .Subject = subject,
                .NoteText = body,
                .RecipCount = 1,
                .Recips = recipPtr,
                .FileCount = 1,
                .Files = filePtr
            }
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
            Try
                If fileInit Then Marshal.DestroyStructure(filePtr, GetType(MapiFileDesc))
            Catch
            End Try
            Try
                If recipInit Then Marshal.DestroyStructure(recipPtr, GetType(MapiRecipDesc))
            Catch
            End Try
            Marshal.FreeHGlobal(filePtr)
            Marshal.FreeHGlobal(recipPtr)
        End Try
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

    ' Each fallback step reports its own failure into problems and lets the others run: a machine
    ' with no default mail client still ends up with a finished archive on the clipboard and an
    ' open folder. What goes into problems is a localization key naming the step that failed; the
    ' exception goes to the shell's log.

    Public Sub RevealInExplorer(archivePath As String, problems As List(Of String))
        Try
            Process.Start(New ProcessStartInfo("explorer.exe", "/select,""" & archivePath & """") With {.UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("send logs: explorer", ex)
            problems.Add("logs_problem_explorer")
        End Try
    End Sub

    ''' <summary>
    ''' Places the archive onto the clipboard as a file drop list on the STA UI thread
    ''' (DIAGNOSTIC-REPORT 0.16 invariant 3, CLIPBOARD-GUARD 0.12 item A).
    ''' </summary>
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

    Public Sub CopyPathToClipboard(archivePath As String, problems As List(Of String))
        Try
            Clipboard.SetText(archivePath)
        Catch ex As Exception
            ShellLog.Write("send logs: clipboard", ex)
            problems.Add("logs_problem_clipboard")
        End Try
    End Sub

    Public Sub OpenMailClient(archivePath As String, problems As List(Of String))
        Try
            Dim url As String = "mailto:" & AuthorEmail &
                                "?subject=" & Uri.EscapeDataString(MailSubject()) &
                                "&body=" & Uri.EscapeDataString(MailBody(archivePath))
            Process.Start(New ProcessStartInfo() With {.FileName = url, .UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("send logs: mail program", ex)
            problems.Add("logs_problem_mail")
        End Try
    End Sub

    ' Subject and body stay English whatever the GUI language is - they are read by the author.
    Public Function MailSubject() As String
        Return "FileDO logs " & BuildStamp() & " " & DateTime.Now.ToString("yyyyMMdd-HHmmss")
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
