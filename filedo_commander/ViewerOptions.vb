Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization

' The choices of Settings > Programs > Viewer as the F3 viewer and quick view use them (FILEDO-0384).
Friend NotInheritable Class ViewerOptions

    Public Const QuickViewText As String = "text"
    Public Const QuickViewHex As String = "hex"

    Public Property Wrap As Boolean
    Public Property WrapWidth As Integer
    Public Property FallbackEncoding As ViewerEncoding = ViewerEncoding.Auto
    Public Property HexBytesPerLine As Integer = TextViewerBuffer.DefaultHexBytesPerLine
    Public Property CaseSensitive As Boolean
    Public Property WholeWord As Boolean

    Public Shared Function Read(file As SettingsStore.SettingsFile) As ViewerOptions
        Dim hexWidth As Integer
        If Not Integer.TryParse(file.GetString(SettingsPageViewer.KeyHexWidth, ""), NumberStyles.None, CultureInfo.InvariantCulture, hexWidth) Then
            hexWidth = TextViewerBuffer.DefaultHexBytesPerLine
        End If
        Return New ViewerOptions With {
            .Wrap = file.GetFlag(SettingsPageViewer.KeyWrap, True),
            .WrapWidth = CInt(Math.Clamp(file.GetNumber(SettingsPageViewer.KeyWidth, 0), 0, 512)),
            .FallbackEncoding = EncodingOf(file.GetString(SettingsPageViewer.KeyEncoding, "")),
            .HexBytesPerLine = TextViewerBuffer.ClampHexWidth(hexWidth),
            .CaseSensitive = file.GetFlag(SettingsPageViewer.KeyCaseSensitive, False),
            .WholeWord = file.GetFlag(SettingsPageViewer.KeyWholeWord, False)
        }
    End Function

    ' UTF-8 is what the viewer finds out by itself, so it leaves the detection alone.
    Private Shared Function EncodingOf(name As String) As ViewerEncoding
        Select Case If(name, "").ToLowerInvariant()
            Case "utf-16" : Return ViewerEncoding.Utf16Le
            Case "windows-1251" : Return ViewerEncoding.Windows1251
            Case "windows-1252" : Return ViewerEncoding.Windows1252
            Case Else : Return ViewerEncoding.Auto
        End Select
    End Function

End Class
