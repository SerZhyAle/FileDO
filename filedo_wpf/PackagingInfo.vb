Option Strict On
Option Explicit On
Option Infer On

Imports System.Runtime.InteropServices

' The one packaged-mode (Microsoft Store build) probe, shared by FileDO's window and FileDO Commander
' (FILEDO-0512; Commander links this file). The answer is read once per process.
Public Module PackagingInfo

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode)>
    Private Function GetCurrentPackageFullName(ByRef length As Integer, name As System.Text.StringBuilder) As Integer
    End Function

    Private Const ErrorInsufficientBuffer As Integer = 122
    Private cached As Boolean? = Nothing
    Friend OverrideForTest As Boolean? = Nothing

    Public Function IsPackaged() As Boolean
        If OverrideForTest.HasValue Then Return OverrideForTest.Value
        If cached.HasValue Then Return cached.Value
        cached = Probe()
        Return cached.Value
    End Function

    ' The raw answer of Windows, never cached and never overridden.
    Public Function Probe() As Boolean
        Try
            Dim len = 0
            Return GetCurrentPackageFullName(len, Nothing) = ErrorInsufficientBuffer
        Catch
            Return False
        End Try
    End Function

End Module
