Option Strict On
Option Explicit On
Option Infer On

Imports System.Windows

' The pin / absent / glyph data of one help picture, and where a pin goes on it. One file, compiled
' into both programs: filedo_win.exe (HelpCapture.vb) and filedo_commander.exe (HelpCaptureScene.vb,
' FILEDO-0500).
Public Class HelpPin
    Public ElementId As String = ""
    Public X As Double
    Public Y As Double
End Class

Public Class HelpShot
    Public Width As Integer
    Public Height As Integer
    Public ReadOnly Pins As New List(Of HelpPin)()
    Public ReadOnly Absent As New List(Of String)()
    Public ReadOnly Glyphs As New Dictionary(Of String, String)(StringComparer.Ordinal)

    Public Function PinFor(elementId As String) As HelpPin
        Return Pins.FirstOrDefault(Function(p) String.Equals(p.ElementId, elementId, StringComparison.Ordinal))
    End Function

    Public Function GlyphOf(elementId As String) As String
        Dim id As String = Nothing
        Return If(Glyphs.TryGetValue(elementId, id), id, "")
    End Function
End Class

Friend Module HelpPins

    Private Const Apart As Double = 34.0

    ' Puts the element's pin at the top left of its visible part, moved down past the pins already
    ' there. False (no pin) when too little of the element is in the picture.
    Friend Function TryPlace(shot As HelpShot, elementId As String, bounds As Rect,
                             clientW As Double, clientH As Double, taken As List(Of Point)) As Boolean
        Dim r = Rect.Intersect(bounds, New Rect(0.0, 0.0, clientW, clientH))
        If r.IsEmpty OrElse r.Width < 6.0 OrElse r.Height < 6.0 Then Return False

        Dim x = r.Left + 2.0
        Dim y = Math.Max(r.Top, 8.0)
        Dim moved = True
        Dim guard = 0
        While moved AndAlso guard < 12
            moved = False
            guard += 1
            For Each q In taken
                If Math.Abs(q.X - x) < Apart AndAlso Math.Abs(q.Y - y) < Apart Then
                    y = q.Y + Apart
                    moved = True
                End If
            Next
        End While
        y = Math.Min(y, clientH - 8.0)
        taken.Add(New Point(x, y))
        shot.Pins.Add(New HelpPin() With {
            .ElementId = elementId,
            .X = 100.0 * x / clientW,
            .Y = 100.0 * y / clientH
        })
        Return True
    End Function

End Module
