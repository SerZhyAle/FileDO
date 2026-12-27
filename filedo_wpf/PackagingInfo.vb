Option Strict On
Option Explicit On
Option Infer On

' The one packaged-mode (Microsoft Store build) probe, shared by FileDO's window and FileDO Commander
' (FILEDO-0512; Commander links this file). Delegates to Sza.ActivationKit.PackageInfo (FILEDO-1754).
Public Module PackagingInfo

    Private cached As Boolean? = Nothing
    Friend OverrideForTest As Boolean? = Nothing

    Public Function IsPackaged() As Boolean
        If OverrideForTest.HasValue Then Return OverrideForTest.Value
        If cached.HasValue Then Return cached.Value
        cached = Probe()
        Return cached.Value
    End Function

    ' The Windows answer via Sza.ActivationKit (cached by the library per process; never overridden).
    Public Function Probe() As Boolean
        Try
            Return Sza.ActivationKit.PackageInfo.IsPackaged
        Catch
            Return False
        End Try
    End Function

End Module
