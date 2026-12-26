Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes
Imports System.Text.RegularExpressions

' The owner's colour rules taken over from Total Commander (FILEDO-0556): each rule is a name mask, with
' the age, size and files-or-folders conditions of the saved search behind it, and a colour. Top to bottom,
' the first rule that fits paints the row.
Public NotInheritable Class TcColorRules

    Public Const RolePrefix As String = "tc:"

    Private NotInheritable Class Rule
        Public Role As String
        Public Include As New List(Of String)()
        Public Exclude As New List(Of String)()
        Public AgeCount As Integer = -1
        Public AgeUnit As Integer
        Public SizeOp As Integer = -1
        Public SizeBytes As Long
        ' "0" files only, "1" folders only, "2" both.
        Public Folders As Char = "2"c
    End Class

    Private ReadOnly _rules As New List(Of Rule)()

    ' One saved search as a condition of the editable list (FILEDO-1540); it keeps the stored text, so the
    ' settings round trip is exact, and matches exactly as the rule does here.
    Private NotInheritable Class TcCondition
        Implements IColourCondition

        Private ReadOnly _masks As String
        Private ReadOnly _flags As String
        Private ReadOnly _one As TcColorRules

        Public Sub New(masks As String, flags As String, one As TcColorRules)
            _masks = masks
            _flags = flags
            _one = one
        End Sub

        Public ReadOnly Property Kind As String Implements IColourCondition.Kind
            Get
                Return "tc"
            End Get
        End Property

        Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
            Return _one.Match(item, now) IsNot Nothing
        End Function

        Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
            Return New JsonObject() From {{"kind", "tc"}, {"masks", _masks}, {"flags", _flags}}
        End Function
    End Class

    ' The condition of a saved search, or Nothing when it cannot colour a list.
    Friend Shared Function ParseCondition(masks As String, flags As String) As IColourCondition
        Dim problem As String = Nothing
        Dim rule = Parse(masks, flags, problem)
        If rule Is Nothing Then Return Nothing
        rule.Role = RolePrefix
        Dim one As New TcColorRules()
        one._rules.Add(rule)
        Return New TcCondition(masks, flags, one)
    End Function

    ' The stored rules as entries of the editable list, in their order (FILEDO-1540); none when there are none.
    Friend Shared Function ReadEntries(file As SettingsStore.SettingsFile) As List(Of ColourRuleEntry)
        Dim result As New List(Of ColourRuleEntry)()
        Dim a = TryCast(file.GetNode(TcTakeover.RulesSetting), JsonArray)
        If a Is Nothing Then Return result
        Dim index = 0
        For Each node In a.OfType(Of JsonObject)()
            Dim masks As String = Nothing, flags As String = Nothing, colour As String = Nothing
            If Not Text(node, "masks", masks) OrElse Not Text(node, "color", colour) Then Continue For
            Text(node, "flags", flags)
            Dim condition = ParseCondition(masks, If(flags, ""))
            If condition Is Nothing Then Continue For
            index += 1
            Dim e As New ColourRuleEntry() With {
                .Id = "tc." & index, .Name = masks, .Slot = RolePrefix & colour, .Origin = ColourRuleEntry.OriginTc}
            e.Conditions.Add(condition)
            result.Add(e)
        Next
        Return result
    End Function

    Public ReadOnly Property Count As Integer
        Get
            Return _rules.Count
        End Get
    End Property

    ' The stored rules, or Nothing when none can colour anything.
    Public Shared Function Read(file As SettingsStore.SettingsFile) As TcColorRules
        Dim a = TryCast(file.GetNode(TcTakeover.RulesSetting), JsonArray)
        If a Is Nothing Then Return Nothing
        Dim result As New TcColorRules()
        For Each node In a.OfType(Of JsonObject)()
            Dim masks As String = Nothing, flags As String = Nothing, colour As String = Nothing
            If Not Text(node, "masks", masks) OrElse Not Text(node, "color", colour) Then Continue For
            Text(node, "flags", flags)
            Dim problem As String = Nothing
            Dim rule = Parse(masks, flags, problem)
            If rule Is Nothing Then Continue For
            rule.Role = RolePrefix & colour
            result._rules.Add(rule)
        Next
        Return If(result._rules.Count = 0, Nothing, result)
    End Function

    Private Shared Function Text(node As JsonObject, name As String, ByRef value As String) As Boolean
        Dim v = TryCast(node(name), JsonValue)
        Return v IsNot Nothing AndAlso v.TryGetValue(value)
    End Function

    ' Why a saved search's conditions cannot colour a list, or Nothing when they can.
    Friend Shared Function Problem(masks As String, flags As String) As String
        Dim key = ProblemKey(masks, flags)
        Return If(key Is Nothing, Nothing, CommanderText.T(key))
    End Function

    Friend Shared Function ProblemKey(masks As String, flags As String) As String
        Dim key As String = Nothing
        Parse(masks, flags, key)
        Return key
    End Function

    ' Total Commander's SearchFlags, "|" between: 2 and 3 a date range, 4 and 5 "not older than" (count,
    ' unit: -1 minutes, 0 hours, 1 days, 2 weeks, 3 months, 4 years), 6 to 8 the size (0 =, 1 >, 2 <;
    ' value; unit: bytes, KB, MB, GB), 9 the attribute boxes (the fifth is "directory"; 2 = either).
    Private Shared Function Parse(masks As String, flags As String, ByRef problemKey As String) As Rule
        Dim rule As New Rule()
        Dim parts = If(masks, "").Split("|"c)
        rule.Include.AddRange(Patterns(parts(0)))
        If parts.Length > 1 Then rule.Exclude.AddRange(Patterns(parts(1)))
        Dim f = If(flags, "").Split("|"c)
        Dim field = Function(i As Integer) If(i < f.Length, f(i).Trim(), "")
        If field(2).Length > 0 OrElse field(3).Length > 0 Then
            problemKey = "tc.colorRule.dateRange"
            Return Nothing
        End If
        If field(4).Length > 0 Then
            If Not Integer.TryParse(field(4), rule.AgeCount) OrElse rule.AgeCount < 0 OrElse
               Not Integer.TryParse(field(5), rule.AgeUnit) OrElse rule.AgeUnit < -1 OrElse rule.AgeUnit > 4 Then
                problemKey = "tc.colorRule.badAge"
                Return Nothing
            End If
        End If
        If field(7).Length > 0 Then
            Dim value As Long, unit As Integer
            If Not Integer.TryParse(field(6), rule.SizeOp) OrElse rule.SizeOp < 0 OrElse rule.SizeOp > 2 OrElse
               Not Long.TryParse(field(7), value) OrElse value < 0 OrElse value > Integer.MaxValue OrElse
               Not Integer.TryParse(field(8), unit) OrElse unit < 0 OrElse unit > 3 Then
                problemKey = "tc.colorRule.badSize"
                Return Nothing
            End If
            rule.SizeBytes = value << (10 * unit)
        End If
        Dim boxes = field(9)
        If boxes.Length > 0 Then
            If boxes.Length < 5 OrElse boxes.Where(Function(ch, i) i <> 4 AndAlso ch <> "2"c).Any() Then
                problemKey = "tc.colorRule.attribute"
                Return Nothing
            End If
            rule.Folders = boxes(4)
        End If
        Return rule
    End Function

    ' Masks are separated by spaces or ";", quoted when they hold a space; a word with no wildcard and no
    ' dot matches any name that holds it, as in Total Commander.
    Private Shared Iterator Function Patterns(text As String) As IEnumerable(Of String)
        For Each m As Match In Regex.Matches(text, """([^""]*)""|[^;\s""]+")
            Dim p = If(m.Groups(1).Success, m.Groups(1).Value, m.Value)
            If p.Length = 0 Then Continue For
            Yield If(p.IndexOfAny({"*"c, "?"c, "."c}) < 0, "*" & p & "*", p)
        Next
    End Function

    Friend Shared Function Fits(pattern As String, name As String) As Boolean
        If IO.Enumeration.FileSystemName.MatchesSimpleExpression(pattern, name, True) Then Return True
        ' "name.*" and "name." also fit a name with no extension.
        If name.Contains("."c) Then Return False
        Dim stem = If(pattern.EndsWith(".*", StringComparison.Ordinal), pattern.Substring(0, pattern.Length - 2),
                      If(pattern.EndsWith("."c), pattern.Substring(0, pattern.Length - 1), Nothing))
        Return stem IsNot Nothing AndAlso IO.Enumeration.FileSystemName.MatchesSimpleExpression(stem, name, True)
    End Function

    Private Shared Function Oldest(rule As Rule, now As DateTime) As DateTime
        Dim n = Math.Min(rule.AgeCount, 1000)
        Select Case rule.AgeUnit
            Case -1 : Return now.AddMinutes(-n)
            Case 0 : Return now.AddHours(-n)
            Case 1 : Return now.AddDays(-n)
            Case 2 : Return now.AddDays(-7 * n)
            Case 3 : Return now.AddMonths(-n)
            Case Else : Return now.AddYears(-n)
        End Select
    End Function

    ' The ink role ("tc:#RRGGBB") of the first rule that fits the row, or Nothing.
    Public Function Match(item As PanelItem, now As DateTime) As String
        For Each r In _rules
            If r.Folders = If(item.IsFolder, "0"c, "1"c) Then Continue For
            If r.AgeCount >= 0 AndAlso item.Modified < Oldest(r, now) Then Continue For
            If r.SizeOp >= 0 Then
                If item.IsFolder Then Continue For
                If Not If(r.SizeOp = 0, item.Size = r.SizeBytes, If(r.SizeOp = 1, item.Size > r.SizeBytes, item.Size < r.SizeBytes)) Then Continue For
            End If
            Dim name = item.Name
            If r.Include.Count > 0 AndAlso Not r.Include.Any(Function(p) Fits(p, name)) Then Continue For
            If r.Exclude.Any(Function(p) Fits(p, name)) Then Continue For
            Return r.Role
        Next
        Return Nothing
    End Function

End Class
