Option Strict On
Option Explicit On
Option Infer On

Imports System.Text

' The name this PC goes by in the account (DEVICE-EXCHANGE item JA, rules DN-1, DN-2, DN-4 and DN-5; FILEDO-1593).
' Pure: nothing is read but the computer name, and only when the caller gives none.
Friend Module ExchangeDeviceName

    Public Const ShortProgramName As String = "FileDO"
    Public Const FallbackHost As String = "Windows PC"
    Public Const MaxLength As Integer = 64

    ' "<host> (FileDO)": the host is cut so that the suffix stays whole, and a host that ends with it gets no second one.
    Public Function DefaultName(Optional machine As String = Nothing) As String
        Dim words = If(machine, Environment.MachineName).Split(CType(Nothing, Char()), StringSplitOptions.RemoveEmptyEntries)
        Dim host = String.Join(" ", words.Select(AddressOf Clean).Where(Function(w) w.Length > 0))
        If host.Length = 0 Then host = FallbackHost
        Dim suffix = " (" & ShortProgramName & ")"
        If host.EndsWith(suffix, StringComparison.OrdinalIgnoreCase) Then
            suffix = host.Substring(host.Length - suffix.Length)
            host = host.Substring(0, host.Length - suffix.Length)
        End If
        Return Clip(host, MaxLength - suffix.Length) & suffix
    End Function

    ' A name the person typed: trimmed, without control characters, at most 64 long, otherwise as typed.
    Public Function UserName(typed As String) As String
        Return Clip(Clean(If(typed, "")), MaxLength)
    End Function

    ' The name for a sign-in: what was typed, else the name already stored for this account, else the default.
    Public Function ForSignIn(typed As String, stored As String) As String
        Dim name = UserName(typed)
        If name.Length > 0 Then Return name
        If Not String.IsNullOrWhiteSpace(stored) Then Return stored
        Return DefaultName()
    End Function

    ' The computer's or phone's name inside a default name a program of the family gave ("MARK (FMS Share)" is MARK;
    ' the short names are DEVICE-EXCHANGE item DN-1's); any other name as it is.
    Public Function HostPart(name As String) As String
        If String.IsNullOrEmpty(name) Then Return ""
        For Each program In {ShortProgramName, "FMS Share", "FMS Viewer", "FMS Agent", "FMS Android", "FMS Watch", "FMS Web", "FMS", "CyrFlip", "STREAMS Player", "StreamsPlayer"}
            Dim suffix = " (" & program & ")"
            If name.EndsWith(suffix, StringComparison.OrdinalIgnoreCase) Then Return name.Substring(0, name.Length - suffix.Length)
        Next
        Return name
    End Function

    ' Control characters and unpaired surrogates out, ends trimmed.
    Private Function Clean(text As String) As String
        Dim kept As New StringBuilder(text.Length)
        Dim i = 0
        While i < text.Length
            Dim c = text(i)
            If Char.IsHighSurrogate(c) AndAlso i + 1 < text.Length AndAlso Char.IsLowSurrogate(text(i + 1)) Then
                kept.Append(c).Append(text(i + 1))
                i += 2
                Continue While
            End If
            If Not Char.IsControl(c) AndAlso Not Char.IsSurrogate(c) Then kept.Append(c)
            i += 1
        End While
        Return kept.ToString().Trim()
    End Function

    ' At most max UTF-16 units, never half a surrogate pair, no space left at the end.
    Private Function Clip(text As String, max As Integer) As String
        If text.Length <= max Then Return text
        Dim cut = If(Char.IsHighSurrogate(text(max - 1)), max - 1, max)
        Return text.Substring(0, cut).TrimEnd()
    End Function

End Module
