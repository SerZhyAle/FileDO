' The commands of the main window and the tray (BUTTONS 2.0 section 2 rule 1): a command FileDO offers in
' more than one place - a button or rail row, a tray menu item, a key - has one stable id, one localized
' name and one execution path, here, so two places can neither name it nor do it differently. The table
' is data, as DiskShortcuts.All is for the Disk manager, whose row actions are DiskAction (named by
' DiskStates.LabelKey, run by DiskManagerForm.Perform). The self-test walks it (buttons:command-id:*).
'
' An id is never renamed or reused. The name is the caption of the command's button or rail row and the
' text of its menu item. The window's own surface help (F1 and its "?", CONTEXT-HELP) and the rail's pages
' (SETTINGS-NAVIGATION) are not commands of this table.
Friend Enum ShellCommandId
    ShowMain        ' the FileDO main window, in front
    DiskManager     ' the Disk manager window, in front, on the monitor the user is on
    Settings        ' the Settings page of the main window
    StartupSettings ' the startup choice on the Settings page; the tray item shows whether it is on
    HelpIndex       ' the help pages' index: the tray has no surface of its own (CONTEXT-HELP 2.5)
    UnmountAll      ' unmount every mounted container
    StopAll         ' stop every job that can stop
    ExitApp         ' close every window and end the program, asking first while something runs
End Enum

Friend NotInheritable Class ShellCommand
    Public ReadOnly Id As String
    Public ReadOnly Command As ShellCommandId
    Public ReadOnly LabelKey As String
    ' The key in the main window, Keys.None when the command has none.
    Public ReadOnly Chord As Keys

    Public Sub New(id As String, command As ShellCommandId, labelKey As String, chord As Keys)
        Me.Id = id
        Me.Command = command
        Me.LabelKey = labelKey
        Me.Chord = chord
    End Sub
End Class

Friend Module ShellCommands

    ' The main window's command is named as the Disk manager's button for it ("FileDO operations"), the Disk
    ' manager's as its rail row; the tray's items read the same names.
    Friend ReadOnly All As ShellCommand() = {
        New ShellCommand("app.show", ShellCommandId.ShowMain, "vd_mgr_btn_main", Keys.None),
        New ShellCommand("disks.manager", ShellCommandId.DiskManager, RailRow.DiskManagerKey, Keys.Control Or Keys.Shift Or Keys.D),
        New ShellCommand("settings.show", ShellCommandId.Settings, "rail_job_settings", Keys.None),
        New ShellCommand("settings.startup", ShellCommandId.StartupSettings, "settings_startup", Keys.None),
        New ShellCommand("help.index", ShellCommandId.HelpIndex, "tray_help", Keys.None),
        New ShellCommand("disks.unmount-all", ShellCommandId.UnmountAll, "tray_unmount", Keys.None),
        New ShellCommand("jobs.stop-all", ShellCommandId.StopAll, "tray_stop", Keys.None),
        New ShellCommand("app.exit", ShellCommandId.ExitApp, "tray_exit", Keys.None)
    }

    Friend Function Find(command As ShellCommandId) As ShellCommand
        For Each c In All
            If c.Command = command Then Return c
        Next
        Return Nothing
    End Function

    Friend Function FindId(id As String) As ShellCommand
        For Each c In All
            If String.Equals(c.Id, id, StringComparison.Ordinal) Then Return c
        Next
        Return Nothing
    End Function

    ' The command a key of the main window is, or Nothing.
    Friend Function ForChord(keyData As Keys) As ShellCommand
        If keyData = Keys.None Then Return Nothing
        For Each c In All
            If c.Chord = keyData Then Return c
        Next
        Return Nothing
    End Function

    ' The command's one name, in the window's language.
    Friend Function LabelFor(command As ShellCommandId) As String
        Return Localization.T(Find(command).LabelKey)
    End Function

    ' " (Ctrl+Shift+D)" for a tooltip, or "" when the command has no key.
    Friend Function KeySuffix(command As ShellCommandId) As String
        Dim c = Find(command)
        If c Is Nothing OrElse c.Chord = Keys.None Then Return ""
        Return " (" & DiskShortcuts.KeyText(c.Chord) & ")"
    End Function

    ' The one execution path. `from` is the window the request came from; the tray belongs to no window of
    ' ours and passes Nothing, so the monitor the pointer is on decides where a window comes forward
    ' (APP-SETTINGS 0.7 rule 1, SETTINGS-NAVIGATION 2.4 item H).
    Friend Sub Run(command As ShellCommandId, from As Form)
        Select Case command
            Case ShellCommandId.DiskManager
                AppHost.OpenDiskManager(from)
                Return
            Case ShellCommandId.HelpIndex
                Help.OpenIndex(from)
                Return
        End Select
        Dim host = AppHost.Current
        If host Is Nothing Then Return
        Select Case command
            Case ShellCommandId.ShowMain : host.ShowShell()
            Case ShellCommandId.Settings, ShellCommandId.StartupSettings : host.ShowSettings(from)
            Case ShellCommandId.UnmountAll : host.UnmountAll()
            Case ShellCommandId.StopAll : host.StopJobs()
            Case ShellCommandId.ExitApp : host.RequestExit()
        End Select
    End Sub
End Module
