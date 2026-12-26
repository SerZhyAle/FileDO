Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows
Imports System.Windows.Input

' Stable command ids and single execution path for main window and tray commands (BUTTONS 2.0 section 2 rule 1).
' Pure WPF port of filedo_win_vb/ShellCommands.vb.
Public Enum ShellCommandId
    ShowMain
    DiskManager
    Settings
    StartupSettings
    HelpIndex
    UnmountAll
    StopAll
    ExitApp
    SafeExit
End Enum

Public NotInheritable Class ShellCommand
    Public ReadOnly Id As String
    Public ReadOnly Command As ShellCommandId
    Public ReadOnly LabelKey As String
    Public ReadOnly Key As Key
    Public ReadOnly Modifiers As ModifierKeys

    Public Sub New(id As String, command As ShellCommandId, labelKey As String,
                   Optional key As Key = Key.None, Optional modifiers As ModifierKeys = ModifierKeys.None)
        Me.Id = id
        Me.Command = command
        Me.LabelKey = labelKey
        Me.Key = key
        Me.Modifiers = modifiers
    End Sub
End Class

Public Module ShellCommands

    Public ReadOnly All As ShellCommand() = {
        New ShellCommand("app.show", ShellCommandId.ShowMain, "vd_mgr_btn_main"),
        New ShellCommand("disks.manager", ShellCommandId.DiskManager, "rail_job_vd_manager", Key.D, ModifierKeys.Control Or ModifierKeys.Shift),
        New ShellCommand("settings.show", ShellCommandId.Settings, "rail_job_settings"),
        New ShellCommand("settings.startup", ShellCommandId.StartupSettings, "settings_startup"),
        New ShellCommand("help.index", ShellCommandId.HelpIndex, "tray_help"),
        New ShellCommand("disks.unmount-all", ShellCommandId.UnmountAll, "tray_unmount"),
        New ShellCommand("jobs.stop-all", ShellCommandId.StopAll, "tray_stop"),
        New ShellCommand("jobs.safe-exit", ShellCommandId.SafeExit, "tray_safe_exit"),
        New ShellCommand("app.exit", ShellCommandId.ExitApp, "tray_exit")
    }

    Public Function Find(command As ShellCommandId) As ShellCommand
        For Each c In All
            If c.Command = command Then Return c
        Next
        Return Nothing
    End Function

    Public Function FindId(id As String) As ShellCommand
        For Each c In All
            If String.Equals(c.Id, id, StringComparison.Ordinal) Then Return c
        Next
        Return Nothing
    End Function

    Public Function LabelFor(command As ShellCommandId) As String
        Dim c = Find(command)
        Return If(c Is Nothing, "", Localization.T(c.LabelKey))
    End Function

    Public Sub Run(command As ShellCommandId, Optional fromWindow As Window = Nothing)
        Dim host = AppHost.Current
        If host Is Nothing Then Return
        Select Case command
            Case ShellCommandId.DiskManager
                host.OpenDiskManagerFromWindow(fromWindow)
            Case ShellCommandId.HelpIndex
                host.OpenHelpIndex()
            Case ShellCommandId.ShowMain
                host.ShowShell()
            Case ShellCommandId.Settings, ShellCommandId.StartupSettings
                host.ShowSettings(fromWindow)
            Case ShellCommandId.UnmountAll
                host.UnmountAll()
            Case ShellCommandId.StopAll
                host.StopJobs()
            Case ShellCommandId.ExitApp
                host.RequestExit()
            Case ShellCommandId.SafeExit
                host.StopAtSafePointAndExit()
        End Select
    End Sub

End Module
