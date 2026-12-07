Imports System.IO
Imports Microsoft.Win32

' Self-tests for the configurable Explorer context menu (FILEDO-0263).
' Exercises catalog integrity, command building, --context-op launch parsing,
' scratch HKCU registry writes/updates/removals with ownership checks, packaged
' build guards, and ShellForm pre-filled job/command routing.
Partial Public Module SelfTest

    Private Sub CheckContextMenu()
        ' 1. Catalog integrity and 5-locale coverage.
        Dim fileOps = ContextMenu.FileOps().ToList()
        Dim folderOps = ContextMenu.FolderOps().ToList()
        Check("ctx:catalog-count", fileOps.Count = 9 AndAlso folderOps.Count = 13,
              fileOps.Count.ToString() & " file, " & folderOps.Count.ToString() & " folder")
        Check("ctx:ids-unique",
              ContextMenu.AllOps.Select(Function(o) o.Id).Distinct(StringComparer.Ordinal).Count() = ContextMenu.AllOps.Length, "")
        Check("ctx:file-keys-unique",
              fileOps.Select(Function(o) o.KeyName).Distinct(StringComparer.Ordinal).Count() = fileOps.Count, "")
        Check("ctx:folder-keys-unique",
              folderOps.Select(Function(o) o.KeyName).Distinct(StringComparer.Ordinal).Count() = folderOps.Count, "")
        Check("ctx:glyphs-drawable",
              ContextMenu.AllOps.All(Function(o) Glyphs.IsDrawable(o.IconId)), "")

        Dim defaults = ContextMenu.DefaultSelectedIds()
        Check("ctx:defaults-non-destructive",
              defaults.Contains("folder_backup") AndAlso defaults.Contains("file_secure") AndAlso
              defaults.Contains("file_info") AndAlso defaults.Contains("folder_info") AndAlso
              Not defaults.Contains("file_wipe") AndAlso Not defaults.Contains("folder_wipe") AndAlso
              Not defaults.Contains("folder_clean") AndAlso Not defaults.Contains("folder_fill") AndAlso
              Not defaults.Contains("file_rehash") AndAlso Not defaults.Contains("folder_rehash"), "")

        Dim missingLoc As New List(Of String)()
        For Each lang In Localization.Languages
            Dim dict = Localization.GetDict(lang)
            For Each op In ContextMenu.AllOps
                If Not dict.ContainsKey(op.LabelKey) Then missingLoc.Add(lang & ":" & op.LabelKey)
                If Not dict.ContainsKey(op.HintKey) Then missingLoc.Add(lang & ":" & op.HintKey)
            Next
        Next
        Check("ctx:locale-keys", missingLoc.Count = 0, String.Join(", ", missingLoc.Take(6).ToArray()))

        ' 2. Command builder.
        Dim guiExe = "C:\Apps\FileDO\filedo_win.exe"
        Dim cliExe = "C:\Apps\FileDO\filedo.exe"
        Dim backupOp = ContextMenu.FindById("folder_backup")
        Dim wipeOp = ContextMenu.FindById("file_wipe")
        Check("ctx:cmd-gui-backup",
              ContextMenu.BuildCommand(guiExe, cliExe, backupOp) = """C:\Apps\FileDO\filedo_win.exe"" --context-op backup --path ""%1""", "")
        Check("ctx:cmd-cli-wipe",
              ContextMenu.BuildCommand(guiExe, cliExe, wipeOp) = """C:\Apps\FileDO\filedo.exe"" file ""%1"" wipe --pause --no-history", "")

        ' 3. Launch parser and Program seam.
        Dim tempDir = Path.Combine(Path.GetTempPath(), "filedo_ctx_test_" & Guid.NewGuid().ToString("N"))
        Dim tempFile = Path.Combine(tempDir, "sample.txt")
        Directory.CreateDirectory(tempDir)
        File.WriteAllText(tempFile, "x")
        Try
            Dim op = "", target = "", jobKey = ""
            Dim autoRun = False
            Check("ctx:parse-folder-backup",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op", "backup", "--path", tempDir}, op, target, jobKey, autoRun) = 0 AndAlso
                  op = "backup" AndAlso jobKey = "rail_job_backup" AndAlso Not autoRun AndAlso
                  String.Equals(target, Path.GetFullPath(tempDir), StringComparison.OrdinalIgnoreCase), "")
            Check("ctx:parse-file-secure",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op=secure", "--path=" & tempFile}, op, target, jobKey, autoRun) = 0 AndAlso
                  op = "secure" AndAlso jobKey = "rail_job_secure" AndAlso Not autoRun, "")
            Check("ctx:parse-info-autorun",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op", "info", "--path", tempDir}, op, target, jobKey, autoRun) = 0 AndAlso
                  jobKey = "rail_job_info" AndAlso autoRun, "")
            Check("ctx:parse-rehash",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op", "rehash", "--path", tempFile}, op, target, jobKey, autoRun) = 0 AndAlso
                  jobKey = "rail_job_command" AndAlso Not autoRun, "")
            Check("ctx:parse-missing-target",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op", "backup", "--path", Path.Combine(tempDir, "missing")}, op, target, jobKey, autoRun) = 11, "")
            Check("ctx:parse-bad-op",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op", "bogus", "--path", tempDir}, op, target, jobKey, autoRun) = 10, "")
            Check("ctx:parse-missing-path",
                  Program.ParseContextOpForTest({"filedo_win.exe", "--context-op", "backup"}, op, target, jobKey, autoRun) = 10, "")
            Check("ctx:parse-ignores-open",
                  Program.ParseContextOpForTest({"filedo_win.exe", "open", "--path", tempFile}, op, target, jobKey, autoRun) = -1, "")

            ' 4. Registry sync on scratch HKCU seam.
            Dim regRoot = "Software\FileDO\selftest-ctx-" & Guid.NewGuid().ToString("N")
            ContextMenu.RegRootForTest = regRoot
            Try
                Dim en = Localization.GetDict("en")
                ContextMenu.SyncRegistry(True, {"file_secure", "file_wipe", "folder_backup", "folder_wipe"}, guiExe, cliExe, en)
                Dim classesPath = regRoot & "\Classes"
                Using fg = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath, False),
                      dg = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FolderGroupRelPath, False)
                    Check("ctx:reg-groups-created",
                          fg IsNot Nothing AndAlso dg IsNot Nothing AndAlso
                          CStr(fg.GetValue("MUIVerb")) = ContextMenu.DefaultGroupLabel AndAlso
                          CStr(fg.GetValue("SubCommands")) = "" AndAlso
                          fg.GetValue("") Is Nothing AndAlso
                          CStr(fg.GetValue(ContextMenu.OwnerValueName)) = guiExe AndAlso
                          CStr(dg.GetValue(ContextMenu.OwnerValueName)) = guiExe, "")
                End Using
                Using fSec = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath & "\shell\10Secure", False),
                      fWipe = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath & "\shell\90Wipe", False),
                      fWipeCmd = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath & "\shell\90Wipe\command", False),
                      dBkCmd = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FolderGroupRelPath & "\shell\10Backup\command", False),
                      dWipe = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FolderGroupRelPath & "\shell\99Wipe", False)
                    Check("ctx:reg-items-and-separators",
                          fSec IsNot Nothing AndAlso fSec.GetValue("CommandFlags") Is Nothing AndAlso
                          fWipe IsNot Nothing AndAlso CInt(fWipe.GetValue("CommandFlags")) = &H20 AndAlso
                          fWipeCmd IsNot Nothing AndAlso CStr(fWipeCmd.GetValue("")).Contains("file ""%1"" wipe --pause --no-history") AndAlso
                          dBkCmd IsNot Nothing AndAlso CStr(dBkCmd.GetValue("")).Contains("--context-op backup --path ""%1""") AndAlso
                          dWipe IsNot Nothing AndAlso CInt(dWipe.GetValue("CommandFlags")) = &H20, "")
                End Using

                ' Re-apply with only folder_backup: file group removed, folder group drops 99Wipe.
                ContextMenu.SyncRegistry(True, {"folder_backup"}, guiExe, cliExe, en)
                Using fgAfter = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath, False),
                      dgBk = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FolderGroupRelPath & "\shell\10Backup", False),
                      dgWipe = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FolderGroupRelPath & "\shell\99Wipe", False)
                    Check("ctx:reg-subset-update", fgAfter Is Nothing AndAlso dgBk IsNot Nothing AndAlso dgWipe Is Nothing, "")
                End Using

                ' Disable removes both groups.
                ContextMenu.SyncRegistry(False, {"folder_backup"}, guiExe, cliExe, en)
                Using dgAfter = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FolderGroupRelPath, False)
                    Check("ctx:reg-disable-removes", dgAfter Is Nothing, "")
                End Using

                ' Foreign key without FileDO.RegisteredBy must be refused and kept intact.
                Using foreign = Registry.CurrentUser.CreateSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath)
                    foreign.SetValue("", "Foreign")
                End Using
                Dim refused = False
                Try
                    ContextMenu.SyncRegistry(False, {}, guiExe, cliExe, en)
                Catch ex As InvalidOperationException
                    refused = True
                End Try
                Using foreignStill = Registry.CurrentUser.OpenSubKey(classesPath & "\" & ContextMenu.FileGroupRelPath, False)
                    Check("ctx:reg-refuses-foreign", refused AndAlso foreignStill IsNot Nothing, "")
                End Using
            Finally
                ContextMenu.RegRootForTest = Nothing
                Try
                    Registry.CurrentUser.DeleteSubKeyTree(regRoot, False)
                Catch
                End Try
            End Try

            ' 5. Packaged build guard & Settings UI rows.
            Packaging.OverrideForTest = True
            Check("ctx:packaged-apply-refused", Not ContextMenu.Apply(True, {"folder_backup"}, Nothing), "")
            Using pkgView As New SettingsView()
                Check("ctx:packaged-ui-hidden",
                      Not pkgView.Panel.ContextMenuEnabledCheck.Visible AndAlso
                      Not pkgView.Panel.ContextMenuApplyButton.Visible AndAlso
                      pkgView.Panel.ContextMenuOpChecks.Count = 0, "")
            End Using
            Packaging.OverrideForTest = False
            Using view As New SettingsView()
                Check("ctx:desktop-ui-ops",
                      view.Panel.ContextMenuOpChecks.Count = ContextMenu.AllOps.Length AndAlso
                      view.Panel.Groups.Any(Function(g) g.GroupId = "context-menu"), "")
            End Using

            ' 6. ShellForm launch routing for folder backup & command rehash.
            Dim bkLaunch = ContextMenu.ParseLaunch({"filedo_win.exe", "--context-op", "backup", "--path", tempDir})
            Using sf As New ShellForm(tempDir, Nothing, bkLaunch)
                Check("ctx:shellform-backup",
                      sf.CurrentRailKey() = "rail_job_backup" AndAlso
                      sf.JobViewForTest.CurrentCommand().Contains("backup") AndAlso
                      sf.JobViewForTest.CurrentCommand().Contains(Path.GetFullPath(tempDir)), "")
            End Using
            Dim rhLaunch = ContextMenu.ParseLaunch({"filedo_win.exe", "--context-op", "rehash", "--path", tempFile})
            Using sf2 As New ShellForm(tempFile, Nothing, rhLaunch)
                Check("ctx:shellform-rehash", sf2.CurrentRailKey() = "rail_job_command", "")
            End Using
        Finally
            Try
                Directory.Delete(tempDir, True)
            Catch
            End Try
        End Try
    End Sub

End Module
