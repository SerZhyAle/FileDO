Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text

' FILEDO-1322: what the statistics window shows, and the text it saves, out of the model
' (UsageStatistics.vb). Rows with zero are left out; the baseline is always there. No WPF types.
Public Module StatisticsView

    Public NotInheritable Class Row
        Public ReadOnly Label As String
        Public ReadOnly Value As String

        Public Sub New(label As String, value As String)
            Me.Label = label
            Me.Value = value
        End Sub

        Public Overrides Function ToString() As String
            Return Label & ": " & Value
        End Function
    End Class

    Private Function T(key As String, lang As String) As String
        Return StatisticsTexts.T(key, lang)
    End Function

    Private Function N(value As Long) As String
        Return value.ToString("N0", CultureInfo.CurrentCulture)
    End Function

    Public Function Duration(seconds As Double, lang As String) As String
        Dim whole = CLng(Math.Floor(Math.Max(0, seconds)))
        If whole < 60 Then Return String.Format(T("stat.seconds", lang), whole)
        If whole < 3600 Then Return String.Format(T("stat.minutes", lang), whole \ 60)
        Return String.Format(T("stat.hours", lang), whole \ 3600, (whole Mod 3600) \ 60)
    End Function

    ' The baseline, then the totals above zero.
    Public Function Main(data As UsageData, lang As String) As List(Of Row)
        Dim all = data.Totals()
        Dim rows As New List(Of Row) From {
            New Row(T("stat.starts", lang), N(all.Starts)),
            New Row(T("stat.active", lang), Duration(all.ActiveSeconds, lang)),
            New Row(T("stat.since", lang), Dash(data.CountingSince)),
            New Row(T("stat.first", lang), Dash(data.FirstStart)),
            New Row(T("stat.firstVersion", lang), Dash(data.FirstVersion))}
        If all.Items > 0 Then rows.Add(New Row(T("stat.items", lang), N(all.Items)))
        For Each operation In {"copy", "move", "delete", "other"}
            For Each result In {"done", "stopped", "failed"}
                Dim count As Long = 0
                If all.Runs.TryGetValue(operation & "." & result, count) AndAlso count > 0 Then
                    rows.Add(New Row(T("stat.op." & operation, lang) & ", " & T("stat.res." & result, lang), N(count)))
                End If
            Next
            Dim seconds As Double = 0
            If all.RunSeconds.TryGetValue(operation, seconds) AndAlso seconds >= 1 Then
                rows.Add(New Row(String.Format(T("stat.runTime", lang), T("stat.op." & operation, lang)), Duration(seconds, lang)))
            End If
        Next
        Return rows
    End Function

    Private Function Dash(text As String) As String
        Return If(String.IsNullOrEmpty(text), "-", text)
    End Function

    ' Newest day first.
    Public Function ByDay(data As UsageData, lang As String) As List(Of Row)
        Dim rows As New List(Of Row)()
        For Each pair In data.Days.Reverse()
            Dim day = pair.Value
            Dim parts As New List(Of String)()
            If day.Starts > 0 Then parts.Add(String.Format(T("stat.day.starts", lang), N(day.Starts)))
            If day.ActiveSeconds >= 1 Then parts.Add(String.Format(T("stat.day.active", lang), Duration(day.ActiveSeconds, lang)))
            Part(parts, "stat.day.runs", day.Runs.Values.Sum(), lang)
            Part(parts, "stat.day.items", day.Items, lang)
            Part(parts, "stat.day.actions", day.Actions.Values.Sum(), lang)
            Part(parts, "stat.day.launches", day.Launches.Values.Sum(), lang)
            If parts.Count > 0 Then rows.Add(New Row(pair.Key, String.Join(", ", parts)))
        Next
        Return rows
    End Function

    Private Sub Part(parts As List(Of String), key As String, count As Long, lang As String)
        If count > 0 Then parts.Add(String.Format(T(key, lang), N(count)))
    End Sub

    ' Most used first. actionName: an action id's name in the interface language, Nothing when unknown.
    Public Function ByAction(data As UsageData, lang As String, actionName As Func(Of String, String)) As List(Of Row)
        Return Counted(data.Totals().Actions,
                       Function(id)
                           Select Case id
                               Case "user" : Return T("stat.kind.user", lang)
                               Case "button" : Return T("stat.kind.button", lang)
                               Case "prog.scenario" : Return T("stat.kind.scenario", lang)
                               Case "other" : Return T("stat.kind.other", lang)
                           End Select
                           Return If(actionName(id), id)
                       End Function)
    End Function

    Public Function ByLaunch(data As UsageData, lang As String) As List(Of Row)
        Return Counted(data.Totals().Launches,
                       Function(kind)
                           Dim name As String = Nothing
                           Return If(StatisticsTexts.Lookup("stat.launch." & kind, lang, name), name, T("stat.kind.other", lang))
                       End Function)
    End Function

    Private Function Counted(counts As Dictionary(Of String, Long), name As Func(Of String, String)) As List(Of Row)
        Return counts.Where(Function(p) p.Value > 0).
            Select(Function(p) New With {.Name = name(p.Key), .Count = p.Value}).
            OrderByDescending(Function(p) p.Count).ThenBy(Function(p) p.Name, StringComparer.CurrentCulture).
            Select(Function(p) New Row(p.Name, N(p.Count))).ToList()
    End Function

    ' Why "Detailed" has no days (or, with days, no actions): one sentence.
    Public Function EmptyReason(data As UsageData, mode As StatisticsMode, lang As String) As String
        If mode = StatisticsMode.Off Then Return T("stat.empty.off", lang)
        If data.Days.Count > 0 AndAlso mode = StatisticsMode.Basic Then Return T("stat.empty.basic", lang)
        Return T("stat.empty.none", lang)
    End Function

    Public Function DaysBefore(data As UsageData, first As String) As Integer
        Return data.Days.Keys.Where(Function(d) String.CompareOrdinal(d, first) < 0).Count()
    End Function

    ' The figures shown, plus the program's and Windows' versions (USAGE-STATISTICS rule 3).
    Public Function SavedText(data As UsageData, lang As String, version As String, windows As String,
                              actionName As Func(Of String, String)) As String
        Dim text As New StringBuilder()
        text.AppendLine("FileDO Commander - " & T("stat.title", lang))
        text.AppendLine("FileDO Commander " & version)
        text.AppendLine(windows)
        Section(text, T("stat.view.main", lang), Main(data, lang))
        Section(text, T("stat.byDay", lang), ByDay(data, lang))
        Section(text, T("stat.byAction", lang), ByAction(data, lang, actionName))
        Section(text, T("stat.byLaunch", lang), ByLaunch(data, lang))
        Return text.ToString()
    End Function

    Private Sub Section(text As StringBuilder, title As String, rows As List(Of Row))
        If rows.Count = 0 Then Return
        text.AppendLine()
        text.AppendLine(title)
        For Each one In rows
            text.AppendLine("  " & one.ToString())
        Next
    End Sub
End Module
