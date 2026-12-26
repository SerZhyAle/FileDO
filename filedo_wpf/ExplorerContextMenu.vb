Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports Microsoft.Win32

' Pure .NET 10 port of filedo_win_vb/ContextMenu.vb (identical registry keys, FileDO.RegisteredBy guard, and 22 ops).
Public Module ExplorerContextMenu

    Public Const GroupKeyName As String = "FileDO.ContextMenu"
    Public Const FileGroupRelPath As String = "*\shell\" & GroupKeyName
    Public Const FolderGroupRelPath As String = "Directory\shell\" & GroupKeyName
    Public Const MachineGroupKeyName As String = "FileDO"
    Public Const MachineFileGroupRelPath As String = "*\shell\" & MachineGroupKeyName
    Public Const MachineFolderGroupRelPath As String = "Directory\shell\" & MachineGroupKeyName
    Public Const OwnerValueName As String = "FileDO.RegisteredBy"
    Public Const DefaultGroupLabel As String = "File DO.."
    Public Const ContainerAppliesTo As String = "System.FileExtension:="".fd-sec"""
    Private Const EcfSeparatorBefore As Integer = &H20
    Private Const ShcneAssocChanged As Integer = &H8000000

    Friend RegRootForTest As String = Nothing
    Friend MachineRegRootForTest As String = Nothing

    <DllImport("shell32.dll")>
    Private Sub SHChangeNotify(wEventId As Integer, uFlags As UInteger, dwItem1 As IntPtr, dwItem2 As IntPtr)
    End Sub

    Public NotInheritable Class ContextMenuOp
        Public ReadOnly Id As String
        Public ReadOnly TargetKind As String
        Public ReadOnly KeyName As String
        Public ReadOnly LabelKey As String
        Public ReadOnly HintKey As String
        Public ReadOnly LaunchOp As String
        Public ReadOnly GuiJobKey As String
        Public ReadOnly AutoRun As Boolean
        Public ReadOnly UsesCli As Boolean
        Public ReadOnly CliArgsTemplate As String
        Public ReadOnly Section As Integer
        Public ReadOnly IconId As String
        Public ReadOnly DefaultSelected As Boolean
        Public ReadOnly AppliesTo As String

        Friend Sub New(id As String, targetKind As String, keyName As String, labelKey As String, hintKey As String,
                       launchOp As String, guiJobKey As String, section As Integer, iconId As String,
                       defaultSelected As Boolean, Optional autoRun As Boolean = False,
                       Optional usesCli As Boolean = False, Optional cliArgsTemplate As String = "",
                       Optional appliesTo As String = "")
            Me.Id = id
            Me.TargetKind = targetKind
            Me.KeyName = keyName
            Me.LabelKey = labelKey
            Me.HintKey = hintKey
            Me.LaunchOp = launchOp
            Me.GuiJobKey = guiJobKey
            Me.Section = section
            Me.IconId = iconId
            Me.DefaultSelected = defaultSelected
            Me.AutoRun = autoRun
            Me.UsesCli = usesCli
            Me.CliArgsTemplate = cliArgsTemplate
            Me.AppliesTo = appliesTo
        End Sub
    End Class

    Public NotInheritable Class ContextLaunch
        Public ReadOnly Op As String
        Public ReadOnly TargetPath As String
        Public ReadOnly GuiJobKey As String
        Public AutoRun As Boolean
        Public ReadOnly ExitCode As Integer
        Public ReadOnly Message As String

        Friend Sub New(op As String, targetPath As String, guiJobKey As String, autoRun As Boolean,
                       exitCode As Integer, message As String)
            Me.Op = op
            Me.TargetPath = targetPath
            Me.GuiJobKey = guiJobKey
            Me.AutoRun = autoRun
            Me.ExitCode = exitCode
            Me.Message = message
        End Sub
    End Class

    Public ReadOnly AllOps As ContextMenuOp() = {
        New ContextMenuOp("file_secure", "file", "10Secure", "rail_job_secure", "ctx_op_file_secure_hint",
                          "secure", "rail_job_secure", 1, "action.secure", True),
        New ContextMenuOp("file_unsecure", "file", "20Unsecure", "rail_job_unsecure", "ctx_op_file_unsecure_hint",
                          "unsecure", "rail_job_unsecure", 1, "action.unsecure", True, appliesTo:=ContainerAppliesTo),
        New ContextMenuOp("file_reveal", "file", "30Reveal", "rail_job_reveal", "ctx_op_file_reveal_hint",
                          "reveal", "rail_job_reveal", 1, "nav.open-external", True, appliesTo:=ContainerAppliesTo),
        New ContextMenuOp("file_restore", "file", "40Restore", "rail_job_restore", "ctx_op_file_restore_hint",
                          "restore", "rail_job_restore", 1, "action.unarchive", True),
        New ContextMenuOp("file_copy", "file", "50Copy", "rail_job_copy", "ctx_op_file_copy_hint",
                          "copy", "rail_job_copy", 2, "action.copy", True),
        New ContextMenuOp("file_check", "file", "60Check", "rail_job_damaged", "ctx_op_file_check_hint",
                          "check", "rail_job_damaged", 3, "action.verify", True),
        New ContextMenuOp("file_info", "file", "70Info", "rail_job_info", "ctx_op_file_info_hint",
                          "info", "rail_job_info", 3, "app.info", True, autoRun:=True),
        New ContextMenuOp("file_rehash", "file", "80Rehash", "ctx_op_rehash", "ctx_op_file_rehash_hint",
                          "rehash", "rail_job_command", 4, "action.verify", False),
        New ContextMenuOp("file_wipe", "file", "90Wipe", "ctx_op_file_wipe", "ctx_op_file_wipe_hint",
                          "", "", 4, "action.wipe", False, usesCli:=True,
                          cliArgsTemplate:="file ""%1"" wipe --pause --no-history"),
        New ContextMenuOp("folder_backup", "folder", "10Backup", "rail_job_backup", "ctx_op_folder_backup_hint",
                          "backup", "rail_job_backup", 1, "action.archive", True),
        New ContextMenuOp("folder_secure", "folder", "20Secure", "rail_job_secure", "ctx_op_folder_secure_hint",
                          "secure", "rail_job_secure", 1, "action.secure", True),
        New ContextMenuOp("folder_copy", "folder", "30Copy", "rail_job_copy", "ctx_op_folder_copy_hint",
                          "copy", "rail_job_copy", 2, "action.copy", True),
        New ContextMenuOp("folder_compare", "folder", "40Compare", "rail_job_compare", "ctx_op_folder_compare_hint",
                          "compare", "rail_job_compare", 2, "action.compare", True),
        New ContextMenuOp("folder_duplicates", "folder", "50Duplicates", "rail_job_duplicates", "ctx_op_folder_duplicates_hint",
                          "cd", "rail_job_duplicates", 2, "action.find-duplicates", True),
        New ContextMenuOp("folder_check", "folder", "60Check", "rail_job_damaged", "ctx_op_folder_check_hint",
                          "check", "rail_job_damaged", 3, "action.verify", True),
        New ContextMenuOp("folder_info", "folder", "70Info", "rail_job_info", "ctx_op_folder_info_hint",
                          "info", "rail_job_info", 3, "app.info", True, autoRun:=True),
        New ContextMenuOp("folder_speed", "folder", "80Speed", "rail_job_speed", "ctx_op_folder_speed_hint",
                          "speed", "rail_job_speed", 3, "feature.speed-test", False),
        New ContextMenuOp("folder_capacity", "folder", "85Capacity", "rail_job_capacity", "ctx_op_folder_capacity_hint",
                          "test", "rail_job_capacity", 3, "feature.capacity-test", False),
        New ContextMenuOp("folder_fill", "folder", "88Fill", "rail_job_fill", "ctx_op_folder_fill_hint",
                          "fill", "rail_job_fill", 3, "action.fill-space", False),
        New ContextMenuOp("folder_rehash", "folder", "90Rehash", "ctx_op_rehash", "ctx_op_folder_rehash_hint",
                          "rehash", "rail_job_command", 4, "action.verify", False),
        New ContextMenuOp("folder_clean", "folder", "95Clean", "rail_job_clean", "ctx_op_folder_clean_hint",
                          "clean", "rail_job_clean", 4, "action.delete", False),
        New ContextMenuOp("folder_wipe", "folder", "99Wipe", "rail_job_wipe", "ctx_op_folder_wipe_hint",
                          "wipe", "rail_job_wipe", 4, "action.wipe", False)
    }

    Public Function FileOps() As IEnumerable(Of ContextMenuOp)
        Return AllOps.Where(Function(o) o.TargetKind = "file")
    End Function

    Public Function FolderOps() As IEnumerable(Of ContextMenuOp)
        Return AllOps.Where(Function(o) o.TargetKind = "folder")
    End Function

    Public Function FindById(id As String) As ContextMenuOp
        If String.IsNullOrEmpty(id) Then Return Nothing
        Return AllOps.FirstOrDefault(Function(o) String.Equals(o.Id, id, StringComparison.Ordinal))
    End Function

    Public Function DefaultSelectedIds() As HashSet(Of String)
        Dim result As New HashSet(Of String)(StringComparer.Ordinal)
        For Each op In AllOps
            If op.DefaultSelected Then result.Add(op.Id)
        Next
        Return result
    End Function

    Public Function NormalizeSelectedIds(ids As IEnumerable(Of String)) As List(Of String)
        Dim chosen As New HashSet(Of String)(StringComparer.Ordinal)
        If ids IsNot Nothing Then
            For Each raw In ids
                If Not String.IsNullOrWhiteSpace(raw) Then chosen.Add(raw.Trim())
            Next
        End If
        Dim ordered As New List(Of String)()
        For Each op In AllOps
            If chosen.Contains(op.Id) Then ordered.Add(op.Id)
        Next
        Return ordered
    End Function

    Public Function ResolveCliExe(guiExe As String) As String
        If String.IsNullOrWhiteSpace(guiExe) Then Return "filedo.exe"
        Dim dir = Path.GetDirectoryName(guiExe)
        If String.IsNullOrEmpty(dir) Then Return "filedo.exe"
        Return Path.Combine(dir, "filedo.exe")
    End Function

    Public Function GroupIconValue(guiExe As String) As String
        Dim dir = If(String.IsNullOrWhiteSpace(guiExe), "", Path.GetDirectoryName(guiExe))
        If Not String.IsNullOrEmpty(dir) Then
            Dim ico = Path.Combine(dir, "FileDO.ico")
            If File.Exists(ico) Then Return ico
        End If
        Return guiExe & ",0"
    End Function

    Public Function MeaningIconValue(guiExe As String, iconId As String) As String
        If String.IsNullOrWhiteSpace(guiExe) OrElse String.IsNullOrWhiteSpace(iconId) Then Return ""
        Dim dir = Path.GetDirectoryName(guiExe)
        If String.IsNullOrEmpty(dir) Then Return ""
        Dim ico = Path.Combine(dir, "icons", iconId & ".ico")
        Return If(File.Exists(ico), ico, "")
    End Function

    Public Function BuildCommand(guiExe As String, cliExe As String, op As ContextMenuOp) As String
        If op Is Nothing Then Return ""
        If op.UsesCli Then
            Return """" & cliExe & """ " & op.CliArgsTemplate
        End If
        Return """" & guiExe & """ --context-op " & op.LaunchOp & " --path ""%1"""
    End Function

    Public Function ParseLaunch(argv As String()) As ContextLaunch
        If argv Is Nothing OrElse argv.Length < 2 Then Return Nothing
        Dim hasSwitch = False
        For k = 1 To argv.Length - 1
            Dim tok = If(argv(k), "")
            If String.Equals(tok, "--context-op", StringComparison.OrdinalIgnoreCase) OrElse
               tok.StartsWith("--context-op=", StringComparison.OrdinalIgnoreCase) Then
                hasSwitch = True
                Exit For
            End If
        Next
        If Not hasSwitch Then Return Nothing

        Dim opVal As String = Nothing
        Dim pathVal As String = Nothing
        Dim seenOp = False
        Dim seenPath = False
        Dim i = 1
        While i < argv.Length
            Dim a = If(argv(i), "")
            If Not a.StartsWith("--", StringComparison.Ordinal) OrElse a.Length = 2 Then
                Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "context launch takes --context-op <op> --path <target>; remove " & a)
            End If
            Dim body = a.Substring(2)
            Dim eq = body.IndexOf("="c)
            Dim name = If(eq >= 0, body.Substring(0, eq), body)
            Dim hasValue = eq >= 0
            Dim value = If(hasValue, body.Substring(eq + 1), "")
            If String.Equals(name, "context-op", StringComparison.OrdinalIgnoreCase) Then
                If seenOp Then Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--context-op is given twice")
                seenOp = True
                If Not hasValue Then
                    If i + 1 >= argv.Length Then Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--context-op needs an operation name")
                    i += 1
                    value = If(argv(i), "")
                End If
                If String.IsNullOrWhiteSpace(value) Then Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--context-op needs an operation name")
                opVal = value.Trim()
            ElseIf String.Equals(name, "path", StringComparison.OrdinalIgnoreCase) Then
                If seenPath Then Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--path is given twice")
                seenPath = True
                If Not hasValue Then
                    If i + 1 >= argv.Length Then Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--path needs a file or folder")
                    i += 1
                    value = If(argv(i), "")
                End If
                If String.IsNullOrWhiteSpace(value) Then Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--path needs a file or folder")
                pathVal = NormalizeQuotedExplorerPath(value)
            Else
                Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--" & name & " is not an option of --context-op")
            End If
            i += 1
        End While

        If Not seenOp OrElse String.IsNullOrWhiteSpace(opVal) Then
            Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--context-op needs an operation name")
        End If
        If Not seenPath OrElse String.IsNullOrWhiteSpace(pathVal) Then
            Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--context-op needs --path <file|folder>")
        End If

        Dim spec = AllOps.FirstOrDefault(Function(o) Not o.UsesCli AndAlso o.LaunchOp <> "" AndAlso
                                                     String.Equals(o.LaunchOp, opVal, StringComparison.OrdinalIgnoreCase))
        If spec Is Nothing Then
            Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "unknown context operation: " & opVal)
        End If

        Dim fullPath As String
        Try
            fullPath = Path.GetFullPath(pathVal)
        Catch ex As Exception
            Return New ContextLaunch(Nothing, Nothing, Nothing, False, 10, "--context-op needs a valid file or folder path")
        End Try
        If Not File.Exists(fullPath) AndAlso Not Directory.Exists(fullPath) Then
            Return New ContextLaunch(Nothing, Nothing, Nothing, False, 11, fullPath & " does not exist.")
        End If
        Return New ContextLaunch(spec.LaunchOp, fullPath, spec.GuiJobKey, spec.AutoRun, 0, Nothing)
    End Function

    Private Function NormalizeQuotedExplorerPath(raw As String) As String
        Dim s = If(raw, "").Trim()
        If s.Length = 3 AndAlso Char.IsLetter(s(0)) AndAlso s(1) = ":"c AndAlso s(2) = """"c Then
            Return s.Substring(0, 2) & "\"
        End If
        If s.EndsWith("\""", StringComparison.Ordinal) Then
            Return s.Substring(0, s.Length - 1)
        End If
        Return s
    End Function

    Public Function IsMachineFileMenuRegistered() As Boolean
        Return IsMachineGroupRegistered(MachineFileGroupRelPath)
    End Function

    Public Function IsMachineFolderMenuRegistered() As Boolean
        Return IsMachineGroupRegistered(MachineFolderGroupRelPath)
    End Function

    Public Function IsMachineMenuRegistered() As Boolean
        Return IsMachineFileMenuRegistered() OrElse IsMachineFolderMenuRegistered()
    End Function

    Private Function IsMachineGroupRegistered(relPath As String) As Boolean
        Using classesKey = OpenMachineClassesKey()
            If classesKey Is Nothing Then Return False
            Using k = classesKey.OpenSubKey(relPath, False)
                Return k IsNot Nothing
            End Using
        End Using
    End Function

    Private Function OpenMachineClassesKey() As RegistryKey
        If Not String.IsNullOrEmpty(MachineRegRootForTest) Then
            Return Registry.CurrentUser.OpenSubKey(MachineRegRootForTest & "\Classes", False)
        End If
        Return Registry.LocalMachine.OpenSubKey("Software\Classes", False)
    End Function

    Public Function Apply(enabled As Boolean, selectedIds As IEnumerable(Of String), ByRef statusMessage As String) As Boolean
        statusMessage = Nothing
        If PackagingInfo.IsPackaged() Then
            statusMessage = Localization.T("settings_ctx_packaged")
            Return False
        End If
        Dim normalized = NormalizeSelectedIds(selectedIds)
        Try
            Dim guiExe = If(Environment.ProcessPath, "filedo_wpf.exe")
            Dim cliExe = ResolveCliExe(guiExe)
            Dim dict = Localization.GetDict(ShellSettings.Language())
            Dim machineFile = IsMachineFileMenuRegistered()
            Dim machineFolder = IsMachineFolderMenuRegistered()
            SyncRegistry(enabled, normalized, guiExe, cliExe, dict)
            ShellSettings.SetContextMenuEnabled(enabled)
            ShellSettings.SetContextMenuOps(normalized)
            If Not enabled Then
                statusMessage = Localization.T("settings_ctx_removed")
            ElseIf normalized.Count = 0 Then
                statusMessage = Localization.T("settings_ctx_empty")
            Else
                Dim wantFiles = normalized.Any(Function(id) FindById(id)?.TargetKind = "file")
                Dim wantFolders = normalized.Any(Function(id) FindById(id)?.TargetKind = "folder")
                Dim suppressedAny = (wantFiles AndAlso machineFile) OrElse (wantFolders AndAlso machineFolder)
                Dim wroteAny = (wantFiles AndAlso Not machineFile) OrElse (wantFolders AndAlso Not machineFolder)
                If suppressedAny AndAlso Not wroteAny Then
                    statusMessage = Localization.T("settings_ctx_hklm_wins")
                ElseIf suppressedAny Then
                    statusMessage = Localization.T("settings_ctx_hklm_wins_partial")
                Else
                    statusMessage = Localization.T("settings_ctx_applied")
                End If
            End If
            Return True
        Catch ex As Exception
            ShellLog.Write("update Windows context menu", ex)
            statusMessage = Localization.Format(Localization.T("settings_ctx_failed"), Problems.Cause(ex))
            Return False
        End Try
    End Function

    ' Re-syncs per-user FileDO.ContextMenu labels immediately after the UI language changes in Settings
    ' when ContextMenuEnabled is active and not suppressed by HKLM (FILEDO-0869).
    Public Sub ResyncForLanguageChange()
        If PackagingInfo.IsPackaged() Then Return
        If Not ShellSettings.ContextMenuEnabled() Then Return
        If IsMachineFileMenuRegistered() AndAlso IsMachineFolderMenuRegistered() Then
            RemoveDoubledMenus()
            Return
        End If
        Dim normalized = NormalizeSelectedIds(ShellSettings.ContextMenuOps())
        If normalized.Count = 0 Then Return
        Try
            Dim guiExe = If(Environment.ProcessPath, "filedo_wpf.exe")
            Dim cliExe = ResolveCliExe(guiExe)
            Dim dict = Localization.GetDict(ShellSettings.Language())
            SyncRegistry(True, normalized, guiExe, cliExe, dict)
        Catch ex As Exception
            ShellLog.Write("resync Windows context menu language", ex)
        End Try
    End Sub

    Public Sub SyncRegistry(enabled As Boolean, selectedIds As IEnumerable(Of String),
                            guiExe As String, cliExe As String, dict As Dictionary(Of String, String))
        Dim selected As New HashSet(Of String)(NormalizeSelectedIds(selectedIds), StringComparer.Ordinal)
        Dim fileList = AllOps.Where(Function(o) o.TargetKind = "file" AndAlso selected.Contains(o.Id)).ToList()
        Dim folderList = AllOps.Where(Function(o) o.TargetKind = "folder" AndAlso selected.Contains(o.Id)).ToList()
        Dim machineFile = IsMachineFileMenuRegistered()
        Dim machineFolder = IsMachineFolderMenuRegistered()
        Dim effFileList = If(enabled AndAlso Not machineFile, fileList, New List(Of ContextMenuOp)())
        Dim effFolderList = If(enabled AndAlso Not machineFolder, folderList, New List(Of ContextMenuOp)())

        Dim basePath = If(String.IsNullOrEmpty(RegRootForTest), "Software\Classes", RegRootForTest & "\Classes")
        Dim writesAnything = effFileList.Count > 0 OrElse effFolderList.Count > 0
        If writesAnything Then
            Using classesKey = Registry.CurrentUser.CreateSubKey(basePath)
                If classesKey Is Nothing Then Throw New IOException("Could not open " & basePath)
                If enabled AndAlso machineFile Then
                    TryRemoveOwnedGroup(classesKey, FileGroupRelPath)
                Else
                    WriteGroup(classesKey, FileGroupRelPath, effFileList, guiExe, cliExe, dict)
                End If
                If enabled AndAlso machineFolder Then
                    TryRemoveOwnedGroup(classesKey, FolderGroupRelPath)
                Else
                    WriteGroup(classesKey, FolderGroupRelPath, effFolderList, guiExe, cliExe, dict)
                End If
            End Using
        Else
            Using classesKey = Registry.CurrentUser.OpenSubKey(basePath, True)
                If classesKey IsNot Nothing Then
                    If enabled AndAlso machineFile Then
                        TryRemoveOwnedGroup(classesKey, FileGroupRelPath)
                    Else
                        WriteGroup(classesKey, FileGroupRelPath, effFileList, guiExe, cliExe, dict)
                    End If
                    If enabled AndAlso machineFolder Then
                        TryRemoveOwnedGroup(classesKey, FolderGroupRelPath)
                    Else
                        WriteGroup(classesKey, FolderGroupRelPath, effFolderList, guiExe, cliExe, dict)
                    End If
                End If
            End Using
        End If

        If String.IsNullOrEmpty(RegRootForTest) Then
            SHChangeNotify(ShcneAssocChanged, 0UI, IntPtr.Zero, IntPtr.Zero)
        End If
    End Sub

    ' The menu of the installer and the per-user one of an earlier start show twice in Explorer. The
    ' per-user one goes when the program starts, not only when Settings are applied (FILEDO-0990).
    Public Function RemoveDoubledMenus() As Boolean
        If PackagingInfo.IsPackaged() Then Return False
        Try
            Dim removed = False
            Dim basePath = If(String.IsNullOrEmpty(RegRootForTest), "Software\Classes", RegRootForTest & "\Classes")
            Using classesKey = Registry.CurrentUser.OpenSubKey(basePath, True)
                If classesKey Is Nothing Then Return False
                If IsMachineFileMenuRegistered() Then removed = TryRemoveOwnedGroup(classesKey, FileGroupRelPath)
                If IsMachineFolderMenuRegistered() Then removed = TryRemoveOwnedGroup(classesKey, FolderGroupRelPath) OrElse removed
            End Using
            If removed AndAlso String.IsNullOrEmpty(RegRootForTest) Then
                SHChangeNotify(ShcneAssocChanged, 0UI, IntPtr.Zero, IntPtr.Zero)
            End If
            Return removed
        Catch ex As Exception
            ShellLog.Write("remove the doubled Explorer menu", ex)
            Return False
        End Try
    End Function

    Private Function TryRemoveOwnedGroup(classesKey As RegistryKey, relPath As String) As Boolean
        Using existing = classesKey.OpenSubKey(relPath, False)
            If existing Is Nothing Then Return False
            Dim owner = TryCast(existing.GetValue(OwnerValueName), String)
            If String.IsNullOrWhiteSpace(owner) Then Return False
        End Using
        classesKey.DeleteSubKeyTree(relPath, False)
        Return True
    End Function

    Private Sub RequireOwnedOrAbsent(classesKey As RegistryKey, relPath As String)
        Using existing = classesKey.OpenSubKey(relPath, False)
            If existing Is Nothing Then Return
            Dim owner = TryCast(existing.GetValue(OwnerValueName), String)
            If String.IsNullOrWhiteSpace(owner) Then
                Throw New InvalidOperationException("Refusing to modify registry key without " & OwnerValueName & ": " & relPath)
            End If
        End Using
    End Sub

    Private Sub WriteGroup(classesKey As RegistryKey, relPath As String, ops As List(Of ContextMenuOp),
                           guiExe As String, cliExe As String, dict As Dictionary(Of String, String))
        RequireOwnedOrAbsent(classesKey, relPath)
        classesKey.DeleteSubKeyTree(relPath, False)
        If ops Is Nothing OrElse ops.Count = 0 Then Return

        Using groupKey = classesKey.CreateSubKey(relPath)
            If groupKey Is Nothing Then Throw New IOException("Could not create " & relPath)
            groupKey.SetValue("MUIVerb", DefaultGroupLabel, RegistryValueKind.String)
            groupKey.SetValue("SubCommands", "", RegistryValueKind.String)
            groupKey.SetValue("Icon", GroupIconValue(guiExe), RegistryValueKind.String)
            groupKey.SetValue(OwnerValueName, guiExe, RegistryValueKind.String)

            Dim prevSection = -1
            For Each op In ops
                Dim label = ResolveLabel(dict, op)
                Dim itemRel = relPath & "\shell\" & op.KeyName
                Using itemKey = classesKey.CreateSubKey(itemRel)
                    If itemKey Is Nothing Then Throw New IOException("Could not create " & itemRel)
                    itemKey.SetValue("", label, RegistryValueKind.String)
                    itemKey.SetValue("MUIVerb", label, RegistryValueKind.String)
                    itemKey.SetValue("MultiSelectModel", "Player", RegistryValueKind.String)
                    If Not String.IsNullOrEmpty(op.AppliesTo) Then
                        itemKey.SetValue("AppliesTo", op.AppliesTo, RegistryValueKind.String)
                    End If
                    Dim iconPath = MeaningIconValue(guiExe, op.IconId)
                    If iconPath <> "" Then itemKey.SetValue("Icon", iconPath, RegistryValueKind.String)
                    If prevSection >= 0 AndAlso op.Section <> prevSection Then
                        itemKey.SetValue("CommandFlags", EcfSeparatorBefore, RegistryValueKind.DWord)
                    End If
                End Using
                Using cmdKey = classesKey.CreateSubKey(itemRel & "\command")
                    If cmdKey Is Nothing Then Throw New IOException("Could not create " & itemRel & "\command")
                    cmdKey.SetValue("", BuildCommand(guiExe, cliExe, op), RegistryValueKind.String)
                End Using
                prevSection = op.Section
            Next
        End Using
    End Sub

    Private Function ResolveLabel(dict As Dictionary(Of String, String), op As ContextMenuOp) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(op.LabelKey, v) AndAlso Not String.IsNullOrWhiteSpace(v) Then
            Return v
        End If
        Return op.Id
    End Function

End Module
