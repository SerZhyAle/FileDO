Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO

' FILEDO-1323: what the logs part of "Statistics and logs" shows, out of the model (ActivityLog.vb).
' No WPF types.
Public Module LogView

    Public NotInheritable Class Row
        Public ReadOnly File As String
        Public ReadOnly Day As String
        Public ReadOnly Size As String

        Public Sub New(file As String, day As String, size As String)
            Me.File = file
            Me.Day = day
            Me.Size = size
        End Sub

        Public Overrides Function ToString() As String
            Return Day & ": " & Size
        End Function
    End Class

    ' files: ActivityLog.Files (oldest first). The rows are newest first; a file gone meanwhile is left out.
    Public Function Rows(files As IEnumerable(Of String), sizeText As Func(Of Long, String)) As List(Of Row)
        Dim list As New List(Of Row)()
        For Each one In files.Reverse()
            Try
                list.Add(New Row(one, Path.GetFileNameWithoutExtension(one).Substring("activity-".Length), sizeText(New FileInfo(one).Length)))
            Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
            End Try
        Next
        Return list
    End Function

    ' The dates to trim to: every listed day but the oldest, which has nothing before it.
    Public Function TrimDays(rows As List(Of Row)) As List(Of String)
        Return rows.Take(Math.Max(0, rows.Count - 1)).Select(Function(r) r.Day).ToList()
    End Function

    Public Function FilesBefore(rows As List(Of Row), day As String) As Integer
        Return rows.Where(Function(r) String.CompareOrdinal(r.Day, day) < 0).Count()
    End Function

    ' The typed number of days, inside 1..MaxKeepDays; what is no number keeps the previous one.
    Public Function KeepDaysFromText(text As String, previous As Integer) As Integer
        Dim value As Long
        If Not Long.TryParse(If(text, "").Trim(), NumberStyles.Integer, CultureInfo.CurrentCulture, value) Then value = previous
        If value = 0 AndAlso previous = 0 Then value = ActivityLog.SuggestedKeepDays
        Return CInt(Math.Max(1L, Math.Min(ActivityLog.MaxKeepDays, value)))
    End Function

    ' Why the list is empty: one sentence.
    Public Function EmptyReason(mode As LogMode, lang As String) As String
        Return StatisticsTexts.T(If(mode = LogMode.Off, "log.empty.off", "log.empty.none"), lang)
    End Function
End Module
