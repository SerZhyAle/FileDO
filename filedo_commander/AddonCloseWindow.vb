Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading
Imports System.Windows.Interop
Imports System.Windows.Threading

' FILEDO-1431: an add-on runs from filedo_commander.exe itself and shows nothing. Windows' Restart
' Manager asks a program to close only through messages to its top-level windows, so without one an
' update cannot close the add-on and then closes no Commander at all. This window is never shown; it
' answers the end-of-session messages and ends the add-on.
Friend Module AddonCloseWindow

    Private Const WmClose As Integer = &H10
    Private Const WmQueryEndSession As Integer = &H11
    Private Const WmEndSession As Integer = &H16

    ' Held so the window lives as long as the process.
    Private _source As HwndSource

    ' Creates the window on a thread of its own and returns when it exists.
    Friend Sub Start()
        Dim ready As New ManualResetEventSlim()
        Dim pump As New Thread(Sub()
                                   Try
                                       ' Style 0: a top-level window without WS_VISIBLE (a message-only
                                       ' window would not receive the end-of-session messages).
                                       _source = New HwndSource(New HwndSourceParameters("FileDO Commander add-on", 0, 0) With {.WindowStyle = 0})
                                       _source.AddHook(AddressOf OnMessage)
                                   Finally
                                       ready.Set()
                                   End Try
                                   Dispatcher.Run()
                               End Sub) With {.IsBackground = True, .Name = "addon-close"}
        pump.SetApartmentState(ApartmentState.STA)
        pump.Start()
        ready.Wait(TimeSpan.FromSeconds(5))
    End Sub

    Private Function OnMessage(hwnd As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
        Select Case msg
            Case WmQueryEndSession
                handled = True
                Return New IntPtr(1)
            Case WmEndSession
                handled = True
                If wParam <> IntPtr.Zero Then Environment.Exit(0)
            Case WmClose
                handled = True
                Environment.Exit(0)
        End Select
        Return IntPtr.Zero
    End Function
End Module
