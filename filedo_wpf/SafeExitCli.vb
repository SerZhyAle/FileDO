Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Threading

' FILEDO-0424: `filedo_win.exe --safe-exit [--wait <seconds>]` - the installers' way to close a running copy.
' It asks the running tray program to "Stop at a safe point and exit" (the same command as the tray menu), then waits
' until no other filedo_win process runs. Exit 0: none runs (also when none ran), 1: one still runs at the deadline,
' 10: bad arguments.
Public NotInheritable Class SafeExitCli

    Public Const DefaultWaitSeconds As Integer = 30
    Public Const MaxWaitSeconds As Integer = 600

    Public ReadOnly WaitSeconds As Integer
    Public ReadOnly Problem As String

    Private Sub New(waitSeconds As Integer, problem As String)
        Me.WaitSeconds = waitSeconds
        Me.Problem = problem
    End Sub

    ' Nothing when argv does not ask for --safe-exit.
    Public Shared Function Parse(argv As String()) As SafeExitCli
        If argv Is Nothing OrElse argv.Length < 2 Then Return Nothing
        If Not String.Equals(argv(1), "--safe-exit", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        If argv.Length = 2 Then Return New SafeExitCli(DefaultWaitSeconds, Nothing)
        Dim value As String = Nothing
        If argv.Length = 4 AndAlso String.Equals(argv(2), "--wait", StringComparison.OrdinalIgnoreCase) Then
            value = argv(3)
        ElseIf argv.Length = 3 AndAlso argv(2).StartsWith("--wait=", StringComparison.OrdinalIgnoreCase) Then
            value = argv(2).Substring(7)
        Else
            Return New SafeExitCli(0, "--safe-exit takes only --wait <seconds>")
        End If
        Dim seconds As Integer
        If Not Integer.TryParse(value, Globalization.NumberStyles.None, Globalization.CultureInfo.InvariantCulture, seconds) OrElse
           seconds > MaxWaitSeconds Then
            Return New SafeExitCli(0, "--wait takes whole seconds from 0 to " & MaxWaitSeconds)
        End If
        Return New SafeExitCli(seconds, Nothing)
    End Function

    Public Function Run() As Integer
        If Problem IsNot Nothing Then
            Console.Error.WriteLine(Problem)
            Return 10
        End If
        ' The deadline covers the copy's own safe-exit wait (AppHost.SafeExitSeconds) plus the asking.
        Dim deadline = DateTime.Now.AddSeconds(WaitSeconds)
        Dim asked = False
        Do
            If OthersRunning() = 0 Then
                Console.WriteLine(If(asked, "FileDO stopped at a safe point.", "FileDO is not running."))
                Return 0
            End If
            If Not asked Then asked = AppHost.HandOverSafeExit()
            If DateTime.Now >= deadline Then Exit Do
            Thread.Sleep(250)
        Loop
        Console.Error.WriteLine("FileDO is still running after " & WaitSeconds & " s.")
        Return 1
    End Function

    Private Shared Function OthersRunning() As Integer
        Dim count = 0
        Try
            Using self = Process.GetCurrentProcess()
                Dim others = Process.GetProcessesByName(self.ProcessName)
                For Each p In others
                    If p.Id <> self.Id Then count += 1
                    p.Dispose()
                Next
            End Using
        Catch ex As Exception
            ShellLog.Write("safe-exit: list running copies", ex)
        End Try
        Return count
    End Function

End Class
