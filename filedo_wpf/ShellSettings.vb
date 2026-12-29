Option Strict On
Option Explicit On
Option Infer On

Imports System.ComponentModel
Imports System.Globalization
Imports System.IO
Imports System.Runtime.InteropServices
Imports Microsoft.Win32

' Shared persistent settings bridge (HKCU\Software\FileDO), packaging probe, and session log.
' Reads and writes the exact registry keys and defaults of filedo_win_vb/ShellSettings.vb.
Public Module ShellSettings

    Private Const PlacementVersion As Integer = 3

    ' The storage core (key path, test dictionary) is SharedPrefs.vb, shared with filedo_commander
    ' (FILEDO-0399); these two forward to it so every caller keeps its spelling.
    Friend Property KeyPathOverride As String
        Get
            Return SharedPrefs.KeyPathOverride
        End Get
        Set(value As String)
            SharedPrefs.KeyPathOverride = value
        End Set
    End Property

    Friend Property ValuesForTest As Dictionary(Of String, Object)
        Get
            Return SharedPrefs.ValuesForTest
        End Get
        Set(value As Dictionary(Of String, Object))
            SharedPrefs.ValuesForTest = value
        End Set
    End Property

    Friend Event ValuesChanged()

    Private ReadOnly resetPrefixes As New HashSet(Of String)(StringComparer.Ordinal)

    Public Const ShellPrefix As String = "Shell"
    Public Const DiskManagerPrefix As String = "DiskManager"

    Private Function ReadValue(name As String) As Object
        Return SharedPrefs.ReadValue(name)
    End Function

    Private Sub WriteValue(name As String, value As Object)
        Dim inTest = ValuesForTest IsNot Nothing
        If Not SharedPrefs.WriteValue(name, value) Then Return
        If inTest Then
            RaiseEvent ValuesChanged()
            Return
        End If
        Try
            RaiseEvent ValuesChanged()
        Catch
        End Try
    End Sub

    ' The border between the operations table and its text, as a share of the width.
    Public Function GuideSplit() As Double
        Dim v = ReadValue("ShellGuideSplit")
        If TypeOf v Is Integer AndAlso CInt(v) >= 100 AndAlso CInt(v) <= 900 Then Return CInt(v) / 1000.0
        Return 0.6
    End Function

    Public Sub SetGuideSplit(ratio As Double)
        Dim value = CInt(Math.Round(ratio * 1000))
        Dim old = ReadValue("ShellGuideSplit")
        If TypeOf old Is Integer AndAlso CInt(old) = value Then Return
        WriteValue("ShellGuideSplit", value)
    End Sub

    ' The width the user gave a window's section list (the rail), in design units - the kit's own scale, so a
    ' change of interface size carries it along. 0 = no choice, the kit's automatic width. Remembered per window
    ' (SETTINGS-NAVIGATION section 2 rule 8); the shell keeps the value name it had before the kit owned the handle.
    Private Function RailWidthValueName(contextKey As String) As String
        If String.Equals(contextKey, "filedo.shell", StringComparison.Ordinal) Then Return "ShellRailWidth"
        Return "ShellRailWidth:" & contextKey
    End Function

    Public Function RailWidthUnits(contextKey As String) As Integer
        Dim v = ReadValue(RailWidthValueName(contextKey))
        If TypeOf v Is Integer AndAlso CInt(v) >= 100 AndAlso CInt(v) <= 2000 Then Return CInt(v)
        Return 0
    End Function

    Public Sub SetRailWidthUnits(contextKey As String, units As Integer)
        Dim name = RailWidthValueName(contextKey)
        Dim value = If(units >= 100 AndAlso units <= 2000, units, 0)
        Dim old = ReadValue(name)
        If TypeOf old Is Integer AndAlso CInt(old) = value Then Return
        If value = 0 AndAlso old Is Nothing Then Return
        WriteValue(name, value)
    End Sub

    ' Column widths, order and sort of a kit list: the kit's ListState as JSON.
    Friend Function ListStateJson(key As String) As String
        Return TryCast(ReadValue("ShellList:" & key), String)
    End Function

    Friend Sub SetListStateJson(key As String, json As String)
        If String.Equals(ListStateJson(key), json, StringComparison.Ordinal) Then Return
        WriteValue("ShellList:" & key, json)
    End Sub

    Public Function Autostart() As String
        Return StartupRegistration.Normalize(TryCast(ReadValue("ShellAutostart"), String))
    End Function

    Public Sub SetAutostart(choice As String)
        WriteValue("ShellAutostart", StartupRegistration.Normalize(choice))
    End Sub

    Public Function MinimizeToTray() As Boolean
        Dim v = ReadValue("ShellMinimizeToTray")
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    Public Sub SetMinimizeToTray(value As Boolean)
        WriteValue("ShellMinimizeToTray", If(value, 1, 0))
    End Sub

    ' APP-COMMANDS rule 13: off until turned on by the person in Settings.
    Public Function AcceptsRestrictedCommands() As Boolean
        Dim v = ReadValue("ShellCommandsRestricted")
        Return TypeOf v Is Integer AndAlso CInt(v) = 1
    End Function

    Public Sub SetAcceptsRestrictedCommands(value As Boolean)
        WriteValue("ShellCommandsRestricted", If(value, 1, 0))
    End Sub

    Public Function FinishNotification() As Boolean
        Return SharedPrefs.FinishNotice()
    End Function

    Public Sub SetFinishNotification(value As Boolean)
        WriteValue(SharedPrefs.FinishNoticeValueName, If(value, 1, 0))
    End Sub

    Public Function ContextMenuEnabled() As Boolean
        Dim v = ReadValue("ContextMenuEnabled")
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    Public Sub SetContextMenuEnabled(enabled As Boolean)
        WriteValue("ContextMenuEnabled", If(enabled, 1, 0))
    End Sub

    Public Function ContextMenuOps() As HashSet(Of String)
        Dim v = TryCast(ReadValue("ContextMenuOps"), String)
        If v Is Nothing Then Return ExplorerContextMenu.DefaultSelectedIds()
        Dim result As New HashSet(Of String)(StringComparer.Ordinal)
        For Each part In v.Split(";"c)
            Dim k = part.Trim()
            If k <> "" AndAlso ExplorerContextMenu.FindById(k) IsNot Nothing Then result.Add(k)
        Next
        Return result
    End Function

    Public Sub SetContextMenuOps(ids As IEnumerable(Of String))
        WriteValue("ContextMenuOps", String.Join(";", ExplorerContextMenu.NormalizeSelectedIds(ids)))
    End Sub

    Public Sub ResetPlacements()
        resetPrefixes.Add(ShellPrefix)
        resetPrefixes.Add(DiskManagerPrefix)
        WriteValue(ShellPrefix & "PlacementV", 0)
        WriteValue(DiskManagerPrefix & "PlacementV", 0)
    End Sub

    ' One value for FileDO's window and Commander (SharedPrefs.vb).
    Public Function ThemeChoice() As String
        Return SharedPrefs.ThemeChoice()
    End Function

    Public Sub SetThemeChoice(choice As String)
        WriteValue(SharedPrefs.ThemeValueName, SharedPrefs.NormalizeThemeChoice(choice))
    End Sub

    Public Function LastPage() As String
        Dim key = TryCast(ReadValue("ShellPage"), String)
        If Not String.IsNullOrWhiteSpace(key) Then Return key
        Return "rail_job_capacity"
    End Function

    Public Sub SetLastPage(key As String)
        WriteValue("ShellPage", If(key, ""))
    End Sub

    Friend Function SettingsGroupExpanded(id As String) As Boolean
        Dim value = ReadValue("SettingsGroup_" & id)
        If TypeOf value Is Integer Then Return CInt(value) <> 0
        If id = "context-menu" OrElse id = "context-menu-folders" Then Return ContextMenuEnabled()
        Return True
    End Function

    Friend Sub SetSettingsGroupExpanded(id As String, expanded As Boolean)
        WriteValue("SettingsGroup_" & id, If(expanded, 1, 0))
    End Sub

    Friend Sub SaveSettingsViewport(anchor As String, offset As Integer)
        Dim clamped = Math.Max(-4096, Math.Min(4096, offset))
        WriteValue("SettingsViewport", If(anchor, "") & ";" & clamped.ToString(CultureInfo.InvariantCulture))
    End Sub

    Friend Function SettingsViewport(ByRef offset As Integer) As String
        offset = 0
        Dim value = TryCast(ReadValue("SettingsViewport"), String)
        If String.IsNullOrEmpty(value) Then Return "appearance"
        Dim fields = value.Split(";"c)
        If fields.Length <> 2 OrElse Not Integer.TryParse(fields(1), NumberStyles.Integer, CultureInfo.InvariantCulture, offset) Then
            Return "appearance"
        End If
        offset = Math.Max(-4096, Math.Min(4096, offset))
        Return fields(0)
    End Function

    Public Function HistoryEnabled() As Boolean
        Dim v = ReadValue("ShellHistory")
        If TypeOf v Is Integer Then Return CInt(v) <> 0
        Return True
    End Function

    Public Sub SetHistoryEnabled(enabled As Boolean)
        WriteValue("ShellHistory", If(enabled, 1, 0))
    End Sub

    ' FILEDO-0605: per-element switches of the run strip. Every element shows by
    ' default; an unset value reads as shown. Each WriteValue raises
    ' ValuesChanged, so the visible strip refreshes on touch.
    Public Function ProgressShowRemaining() As Boolean
        Dim v = ReadValue("ShellProgressRemaining")
        If TypeOf v Is Integer Then Return CInt(v) <> 0
        Return True
    End Function

    Public Sub SetProgressShowRemaining(value As Boolean)
        WriteValue("ShellProgressRemaining", If(value, 1, 0))
    End Sub

    Public Function ProgressShowSpeed() As Boolean
        Dim v = ReadValue("ShellProgressSpeed")
        If TypeOf v Is Integer Then Return CInt(v) <> 0
        Return True
    End Function

    Public Sub SetProgressShowSpeed(value As Boolean)
        WriteValue("ShellProgressSpeed", If(value, 1, 0))
    End Sub

    Public Function ProgressShowTotals() As Boolean
        Dim v = ReadValue("ShellProgressTotals")
        If TypeOf v Is Integer Then Return CInt(v) <> 0
        Return True
    End Function

    Public Sub SetProgressShowTotals(value As Boolean)
        WriteValue("ShellProgressTotals", If(value, 1, 0))
    End Sub

    Public Function ProgressShowTarget() As Boolean
        Dim v = ReadValue("ShellProgressTarget")
        If TypeOf v Is Integer Then Return CInt(v) <> 0
        Return True
    End Function

    Public Sub SetProgressShowTarget(value As Boolean)
        WriteValue("ShellProgressTarget", If(value, 1, 0))
    End Sub

    Public Function CollapsedGroups() As HashSet(Of String)
        Dim set_ As New HashSet(Of String)(StringComparer.Ordinal)
        Dim v = TryCast(ReadValue("ShellRailCollapsed"), String)
        If String.IsNullOrEmpty(v) Then Return set_
        For Each part In v.Split(";"c)
            Dim k = part.Trim()
            If k <> "" Then set_.Add(k)
        Next
        Return set_
    End Function

    Public Sub SetCollapsedGroups(keys As IEnumerable(Of String))
        WriteValue("ShellRailCollapsed", String.Join(";", keys))
    End Sub

    Public Structure Placement
        Public HasValue As Boolean
        Public X As Integer
        Public Y As Integer
        Public Width As Integer
        Public Height As Integer
        Public Maximized As Boolean
        Public Dpi As Integer
    End Structure

    Private Function ReadInt(name As String, ByRef into As Integer) As Boolean
        Dim v = ReadValue(name)
        If TypeOf v Is Integer Then
            into = CInt(v)
            Return True
        End If
        Return False
    End Function

    Public Function LoadPlacement() As Placement
        Return LoadPlacementOf(ShellPrefix)
    End Function

    Public Function LoadPlacementOf(prefix As String) As Placement
        resetPrefixes.Remove(prefix)
        Dim p As New Placement With {.HasValue = False}
        Dim stamp As Integer
        If Not ReadInt(prefix & "PlacementV", stamp) OrElse stamp <> PlacementVersion Then Return p

        Dim x, y, w, h As Integer
        If Not (ReadInt(prefix & "X", x) AndAlso ReadInt(prefix & "Y", y) AndAlso
                ReadInt(prefix & "W", w) AndAlso ReadInt(prefix & "H", h)) Then Return p
        Dim d As Integer = 0
        ReadInt(prefix & "Dpi", d)
        If Not PlacementIsSane(x, y, w, h, d) Then Return p

        p.X = x : p.Y = y : p.Width = w : p.Height = h
        p.HasValue = True
        Dim m As Integer
        If ReadInt(prefix & "Max", m) Then p.Maximized = (m <> 0)
        If d > 0 Then p.Dpi = d
        Return p
    End Function

    Friend Function PlacementIsSane(x As Integer, y As Integer, w As Integer, h As Integer, dpi As Integer) As Boolean
        If Math.Abs(CLng(x)) >= 100000 OrElse Math.Abs(CLng(y)) >= 100000 Then Return False
        If w <= 0 OrElse h <= 0 OrElse w >= 100000 OrElse h >= 100000 Then Return False
        If dpi <> 0 AndAlso (dpi < 48 OrElse dpi > 960) Then Return False
        Return True
    End Function

    Public Sub SavePlacement(x As Integer, y As Integer, width As Integer, height As Integer, maximized As Boolean, dpi As Integer)
        SavePlacementOf(ShellPrefix, x, y, width, height, maximized, dpi)
    End Sub

    Public Sub SavePlacementOf(prefix As String, x As Integer, y As Integer, width As Integer, height As Integer,
                               maximized As Boolean, dpi As Integer)
        If resetPrefixes.Contains(prefix) Then Return
        WriteValue(prefix & "PlacementV", PlacementVersion)
        WriteValue(prefix & "X", x)
        WriteValue(prefix & "Y", y)
        WriteValue(prefix & "W", width)
        WriteValue(prefix & "H", height)
        WriteValue(prefix & "Max", If(maximized, 1, 0))
        WriteValue(prefix & "Dpi", dpi)
    End Sub

    Friend Property LanguageOverride As String
        Get
            Return SharedPrefs.LanguageOverride
        End Get
        Set(value As String)
            SharedPrefs.LanguageOverride = value
        End Set
    End Property

    ' One value for FileDO's window and Commander (SharedPrefs.vb).
    Public Function Language() As String
        Return SharedPrefs.Language()
    End Function

    Public Sub SetLanguage(lang As String)
        If Not Localization.Languages.Contains(lang) OrElse Language() = lang Then Return
        WriteValue(SharedPrefs.LanguageValueName, lang)
        Localization.ResetShellDict()
    End Sub

    Public Function DiskManagerColumns() As List(Of Integer)
        Dim out As New List(Of Integer)()
        Dim v = TryCast(ReadValue("DiskManagerColumns"), String)
        If String.IsNullOrEmpty(v) Then Return out
        For Each part In v.Split(";"c)
            Dim w As Integer
            If Integer.TryParse(part, NumberStyles.Integer, CultureInfo.InvariantCulture, w) AndAlso w >= 0 Then
                out.Add(w)
            End If
        Next
        Return out
    End Function

    Public Sub SetDiskManagerColumns(widths As IEnumerable(Of Integer))
        If widths Is Nothing Then Return
        WriteValue("DiskManagerColumns", String.Join(";", widths.Select(Function(w) Math.Max(0, w).ToString(CultureInfo.InvariantCulture))))
    End Sub

    Public Function DiskManagerSort(ByRef descending As Boolean) As Integer
        descending = False
        Dim v = TryCast(ReadValue("DiskManagerSort"), String)
        If String.IsNullOrEmpty(v) Then Return -1
        Dim parts = v.Split(","c)
        Dim col As Integer
        If parts.Length >= 1 AndAlso Integer.TryParse(parts(0), NumberStyles.Integer, CultureInfo.InvariantCulture, col) Then
            descending = parts.Length >= 2 AndAlso String.Equals(parts(1), "desc", StringComparison.OrdinalIgnoreCase)
            Return col
        End If
        Return -1
    End Function

    Public Sub SetDiskManagerSort(column As Integer, descending As Boolean)
        WriteValue("DiskManagerSort", column.ToString(CultureInfo.InvariantCulture) & "," & If(descending, "desc", "asc"))
    End Sub

    Public Function DiskManagerDetailOpen() As Boolean
        Dim v = ReadValue("DiskManagerDetail")
        If TypeOf v Is Integer Then Return CInt(v) <> 0
        Return True
    End Function

    Public Sub SetDiskManagerDetailOpen(open As Boolean)
        WriteValue("DiskManagerDetail", If(open, 1, 0))
    End Sub

    Public Function DiskManagerCloseNotice() As Boolean
        Dim v = ReadValue("DiskManagerCloseNotice")
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    Public Sub SetDiskManagerCloseNotice(shown As Boolean)
        WriteValue("DiskManagerCloseNotice", If(shown, 1, 0))
    End Sub

    Public Function DiskManagerWelcomed() As Boolean
        Dim v = ReadValue("DiskManagerWelcomed")
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    Public Sub SetDiskManagerWelcomed(shown As Boolean)
        WriteValue("DiskManagerWelcomed", If(shown, 1, 0))
    End Sub

    ' FILEDO-0512: the Store build's one-time "FileDO Commander is here" notice was shown.
    Public Function CommanderNoticeShown() As Boolean
        Dim v = ReadValue("CommanderNoticeShown")
        Return TypeOf v Is Integer AndAlso CInt(v) <> 0
    End Function

    Public Sub SetCommanderNoticeShown(shown As Boolean)
        WriteValue("CommanderNoticeShown", If(shown, 1, 0))
    End Sub

    Friend Const RememberedLimit As Integer = 12
    Friend Const TargetRole As String = "target"
    Friend Const DestinationRole As String = "dest"

    Private Function ReadList(name As String) As List(Of String)
        Dim out As New List(Of String)()
        Dim values = TryCast(ReadValue(name), String())
        If values Is Nothing Then Return out
        For Each s In values
            Dim t = If(s, "").Trim()
            If t = "" Then Continue For
            If out.Any(Function(x) String.Equals(x, t, StringComparison.OrdinalIgnoreCase)) Then Continue For
            out.Add(t)
            If out.Count >= RememberedLimit Then Exit For
        Next
        Return out
    End Function

    Private Sub PushToList(name As String, value As String)
        Dim v = If(value, "").Trim()
        If v = "" OrElse v.Length > 2000 Then Return
        If v.IndexOfAny(New Char() {ControlChars.Cr, ControlChars.Lf, ControlChars.NullChar}) >= 0 Then Return
        Dim list = ReadList(name)
        list.RemoveAll(Function(x) String.Equals(x, v, StringComparison.OrdinalIgnoreCase))
        list.Insert(0, v)
        If list.Count > RememberedLimit Then list.RemoveRange(RememberedLimit, list.Count - RememberedLimit)
        WriteValue(name, list.ToArray())
    End Sub

    Friend Function MayRemember(args As IEnumerable(Of String)) As Boolean
        If Not HistoryEnabled() Then Return False
        If args Is Nothing Then Return False
        For Each a In args
            If a Is Nothing Then Continue For
            If CliRunner.IsCredentialToken(a) Then Return False
            If String.Equals(a, "nohist", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(a, "no_history", StringComparison.OrdinalIgnoreCase) Then Return False
        Next
        Return True
    End Function

    Public Function RecentPaths(role As String) As List(Of String)
        Return ReadList("Recent_" & role)
    End Function

    Public Sub RememberPath(role As String, path As String)
        If Not HistoryEnabled() Then Return
        PushToList("Recent_" & role, path)
    End Sub

    Public Function RecentCommands() As List(Of String)
        Return ReadList("RecentCommands")
    End Function

    Public Sub RememberCommand(line As String)
        PushToList("RecentCommands", line)
    End Sub

    Public Function CommandPageState(field As String) As String
        Return If(TryCast(ReadValue("CommandPage_" & field), String), "")
    End Function

    Public Sub SetCommandPageState(field As String, value As String)
        Dim v = If(value, "")
        If v.Length > 2000 Then v = ""
        If CommandPageState(field) = v Then Return
        WriteValue("CommandPage_" & field, v)
    End Sub

    Public Sub ForgetRemembered()
        WriteValue("Recent_" & TargetRole, Array.Empty(Of String)())
        WriteValue("Recent_" & DestinationRole, Array.Empty(Of String)())
        WriteValue("RecentCommands", Array.Empty(Of String)())
        WriteValue("CommandPage_Op", "")
        WriteValue("CommandPage_Target", "")
        WriteValue("CommandPage_Dest", "")
    End Sub

End Module

Public Module ShellLog

    Friend ReportsDirForTest As String = Nothing
    Private ReadOnly sync As New Object()
    Private session As Sza.DiagnosticsKit.DiagnosticSessionLog = Nothing
    Private sessionDir As String = ""
    Private unavailable As Boolean = False

    Friend ReadOnly Property IsUnavailable As Boolean
        Get
            SyncLock sync
                Return unavailable
            End SyncLock
        End Get
    End Property

    Public Const AppDataDirEnvVar As String = "FILEDO_APP_DATA_DIR"

    Friend Function ResolveAppDataDir() As String
        Dim envDir = Environment.GetEnvironmentVariable(AppDataDirEnvVar)
        If Not String.IsNullOrWhiteSpace(envDir) Then
            Dim trimmed = envDir.Trim()
            Try
                Return Path.GetFullPath(trimmed)
            Catch
                Return trimmed
            End Try
        End If
        Dim appData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData)
        Return Path.Combine(appData, "FileDO")
    End Function

    Public Function GetAppDataDir() As String
        Dim dir = ResolveAppDataDir()
        If Not Directory.Exists(dir) Then Directory.CreateDirectory(dir)
        Return dir
    End Function

    Public Function GetReportsDir() As String
        If Not String.IsNullOrEmpty(ReportsDirForTest) Then Return ReportsDirForTest
        Dim dir = Path.Combine(GetAppDataDir(), "reports")
        If Not Directory.Exists(dir) Then Directory.CreateDirectory(dir)
        Return dir
    End Function

    Private Sub EnsureSessionLocked()
        Dim targetDir = ResolveAppDataDir()
        If session IsNot Nothing AndAlso String.Equals(sessionDir, targetDir, StringComparison.OrdinalIgnoreCase) Then Return
        session?.Dispose()
        session = Nothing
        sessionDir = ""
        Try
            Dim limits As New Sza.DiagnosticsKit.LogLimits() With {
                .MaxFileBytes = 16L * 1024L * 1024L,
                .HeadBytes = 1024L * 1024L,
                .TailBytes = 7L * 1024L * 1024L
            }
            ' DIAGNOSTIC-REPORT rule 4 and section 8 D: ten sessions total, live sessions preserved,
            ' redacted before write and compacted above 16 MB via Sza.DiagnosticsKit.
            session = New Sza.DiagnosticsKit.DiagnosticSessionLog(
                targetDir,
                FileDoDiagnostics.SessionLogPrefix,
                FileDoDiagnostics.Redactor,
                limits,
                Sza.DiagnosticsKit.DiagnosticSessionLog.DefaultMaxSessionFiles)
            sessionDir = targetDir
            unavailable = False
        Catch
            unavailable = True
        End Try
    End Sub

    Private Sub Append(level As String, text As String)
        Try
            SyncLock sync
                EnsureSessionLocked()
                If session Is Nothing Then Return
                session.WriteEntry(level, text)
            End SyncLock
        Catch
        End Try
    End Sub

    Private Function FormatFailure(context As String, failure As Exception) As String
        Return $"{context}: {failure?.GetType().Name}: {failure?.Message}"
    End Function

    Public Sub Write(context As String, ex As Exception)
        Append("ERROR", FormatFailure(context, ex))
    End Sub

    Public Sub Info(message As String)
        Append("INFO", If(message, ""))
    End Sub

    Public Sub Debug(message As String)
        Append("DEBUG", If(message, ""))
    End Sub

    ' Lets the self-test reopen and prune again, releasing the active session log handle.
    Friend Sub ResetForTest()
        SyncLock sync
            session?.Dispose()
            session = Nothing
            sessionDir = ""
            unavailable = False
        End SyncLock
    End Sub

End Module

Public Module TargetPath

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function QueryDosDevice(deviceName As String, targetPath As System.Text.StringBuilder, max As Integer) As Integer
    End Function

    Private Function IsAsciiLetter(c As Char) As Boolean
        Return (c >= "A"c AndAlso c <= "Z"c) OrElse (c >= "a"c AndAlso c <= "z"c)
    End Function

    Public Function IsDriveToken(text As String) As Boolean
        Return text IsNot Nothing AndAlso text.Length = 2 AndAlso IsAsciiLetter(text(0)) AndAlso text(1) = ":"c
    End Function

    Public Function IsFullyQualified(text As String) As Boolean
        If String.IsNullOrEmpty(text) OrElse text.Length < 3 Then Return False
        If IsAsciiLetter(text(0)) AndAlso text(1) = ":"c AndAlso (text(2) = "\"c OrElse text(2) = "/"c) Then Return True
        Return (text(0) = "\"c OrElse text(0) = "/"c) AndAlso (text(1) = "\"c OrElse text(1) = "/"c) AndAlso
               text(2) <> "\"c AndAlso text(2) <> "/"c
    End Function

    Public Function Resolve(text As String) As String
        If String.IsNullOrWhiteSpace(text) Then Return ""
        Dim t = text.Trim()
        If IsDriveToken(t) Then Return t
        If Not IsFullyQualified(t) Then Return Nothing
        Try
            Return Path.GetFullPath(t)
        Catch
            Return t
        End Try
    End Function

    Public Function AsChildSeesIt(text As String) As String
        If String.IsNullOrWhiteSpace(text) Then Return ""
        Dim t = text.Trim()
        Dim resolved = Resolve(t)
        If resolved IsNot Nothing Then Return resolved
        Try
            Return Path.GetFullPath(Path.Combine(CliRunner.GetAppDataDir(), t))
        Catch
            Return t
        End Try
    End Function

    Private Function SystemDriveLetter() As Char
        Try
            Dim root = Environment.GetEnvironmentVariable("SystemRoot")
            If String.IsNullOrEmpty(root) Then root = Environment.GetFolderPath(Environment.SpecialFolder.Windows)
            If Not String.IsNullOrEmpty(root) AndAlso root.Length >= 2 AndAlso root(1) = ":"c Then Return Char.ToUpperInvariant(root(0))
        Catch
        End Try
        Return "C"c
    End Function

    Public Function IsSystemVolumeRoot(target As String) As Boolean
        If String.IsNullOrWhiteSpace(target) Then Return False
        Dim t = target.Trim().Replace("/"c, "\"c)
        If t.StartsWith("\\?\", StringComparison.Ordinal) OrElse t.StartsWith("\\.\", StringComparison.Ordinal) Then
            t = t.Substring(4)
        End If
        If Not (t.Length = 2 OrElse (t.Length = 3 AndAlso t(2) = "\"c)) Then Return False
        If Not IsDriveToken(t.Substring(0, 2)) Then Return False
        Dim letter = Char.ToUpperInvariant(t(0))

        Try
            Dim sb As New System.Text.StringBuilder(1024)
            If QueryDosDevice(letter & ":", sb, sb.Capacity) > 0 Then
                Dim dev = sb.ToString()
                If dev.StartsWith("\??\", StringComparison.Ordinal) Then
                    Dim onto = dev.Substring(4).TrimEnd("\"c)
                    If onto.Length <> 2 OrElse Not IsDriveToken(onto) Then Return False
                    letter = Char.ToUpperInvariant(onto(0))
                End If
            End If
        Catch
        End Try

        Return letter = SystemDriveLetter()
    End Function

    Public Function SystemDriveToken() As String
        Return SystemDriveLetter() & ":"
    End Function

    Public Function OperationsFolder() As String
        Dim temp = Environment.GetEnvironmentVariable("TEMP")
        If String.IsNullOrEmpty(temp) Then temp = Environment.GetEnvironmentVariable("TMP")
        If String.IsNullOrEmpty(temp) Then temp = "C:\TEMP"
        Return Path.Combine(temp, "FileDO_Operations")
    End Function

    Public Function HasOperationsFiles() As Boolean
        If Environment.GetEnvironmentVariable("FILEDO_DISABLE_REDIRECT") = "1" Then Return False
        Try
            Dim folder = OperationsFolder()
            For Each lookIn As String In New String() {folder, Path.Combine(folder, "FileDO_Test")}
                If Not Directory.Exists(lookIn) Then Continue For
                For Each seen As String In Directory.EnumerateFiles(lookIn)
                    Return True
                Next
            Next
        Catch ex As Exception
            ShellLog.Write("look for leftover test files", ex)
        End Try
        Return False
    End Function

End Module

Public Module TargetPathHelper

    Public Function IsDriveToken(text As String) As Boolean
        Return TargetPath.IsDriveToken(text)
    End Function

End Module

Public Module Problems

    ' Never surface raw exception messages on screen (APP-BEHAVIOUR).
    Public Function CauseKey(ex As Exception) As String
        If ex Is Nothing Then Return "shell_cause_unexpected"
        Dim w32 = TryCast(ex, Win32Exception)
        If w32 IsNot Nothing Then
            Select Case w32.NativeErrorCode
                Case 2, 3 : Return "shell_cause_missing"
                Case 5 : Return "shell_cause_access"
                Case 32, 33 : Return "shell_cause_busy"
                Case 1155, 1156, 1157 : Return "shell_cause_no_program"
                Case Else : Return "shell_cause_unexpected"
            End Select
        End If
        If TypeOf ex Is UnauthorizedAccessException OrElse TypeOf ex Is Security.SecurityException Then
            Return "shell_cause_access"
        End If
        If TypeOf ex Is FileNotFoundException OrElse TypeOf ex Is DirectoryNotFoundException OrElse
           TypeOf ex Is DriveNotFoundException OrElse TypeOf ex Is PathTooLongException Then
            Return "shell_cause_missing"
        End If
        If TypeOf ex Is IOException Then
            Select Case ex.HResult And &HFFFF
                Case 32, 33 : Return "shell_cause_busy"
                Case 39, 112 : Return "shell_cause_disk_full"
                Case Else : Return "shell_cause_io"
            End Select
        End If
        Return "shell_cause_unexpected"
    End Function

    Public Function Cause(ex As Exception) As String
        Return Localization.T(CauseKey(ex))
    End Function

End Module
