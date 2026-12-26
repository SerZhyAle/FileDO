Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text.Json.Nodes

' The editable file colour rules (FILEDO-1540, child A of FILEDO-1525): an ordered list of entries, each with a
' stable id, an enabled flag, a name, a set of conditions that must all hold, and a colour slot (the role a
' scheme names a colour for). The list is read and written as one JSON array in the shared settings
' ("colours.rules"). Old settings stay readable: with no list the shipped defaults are built from the old
' "colours.rulesOff" switches, and the owner's Total Commander rules are taken over by TcColorRules.
Public Interface IColourCondition
    ' The condition type written to the settings file; one registered factory reads it back.
    ReadOnly Property Kind As String
    Function Matches(item As PanelItem, now As DateTime) As Boolean
    Function ToJson() As JsonObject
End Interface

' The open point for further condition types (column values, FILEDO P03): register a factory, no matcher edit.
Public NotInheritable Class ColourConditions

    Private Shared ReadOnly Factories As New Dictionary(Of String, Func(Of JsonObject, IColourCondition))(StringComparer.Ordinal)

    Shared Sub New()
        Register("mask", Function(o) New MaskCondition(Str(o, "include"), Str(o, "exclude")))
        Register("kind", Function(o) New KindCondition(Str(o, "value")))
        Register("attr", Function(o) New AttributeCondition(Str(o, "flags")))
        Register("age", Function(o) New AgeCondition(TimeSpan.FromSeconds(Num(o, "seconds"))))
        Register("tc", Function(o) TcColorRules.ParseCondition(Str(o, "masks"), Str(o, "flags")))
        Register(ColumnValueColourCondition.KindName, AddressOf ColumnValueColourCondition.FromJson)
    End Sub

    Public Shared Sub Register(kind As String, factory As Func(Of JsonObject, IColourCondition))
        Factories(kind) = factory
    End Sub

    ' A stored condition; a type nobody registered is kept as it is and never matches.
    Public Shared Function FromJson(o As JsonObject) As IColourCondition
        Dim factory As Func(Of JsonObject, IColourCondition) = Nothing
        If Factories.TryGetValue(Str(o, "kind"), factory) Then
            Dim made = factory(o)
            If made IsNot Nothing Then Return made
        End If
        Return New UnknownCondition(o)
    End Function

    Friend Shared Function Str(o As JsonObject, name As String) As String
        Dim v = TryCast(o(name), JsonValue)
        Dim s As String = Nothing
        Return If(v IsNot Nothing AndAlso v.TryGetValue(s), s, "")
    End Function

    Friend Shared Function Num(o As JsonObject, name As String) As Double
        Dim v = TryCast(o(name), JsonValue)
        Dim d As Double
        Return If(v IsNot Nothing AndAlso v.TryGetValue(d), d, 0.0)
    End Function

End Class

' Name masks: words with a wildcard, a bare extension ("jpg" or ".jpg") and full names, separated by spaces,
' commas or ";". The condition holds when an include mask fits and no exclude mask does.
Public NotInheritable Class MaskCondition
    Implements IColourCondition

    Public ReadOnly Property Include As String
    Public ReadOnly Property Exclude As String
    Private ReadOnly _incMasks As List(Of String)
    Private ReadOnly _excMasks As List(Of String)

    Public Sub New(include As String, exclude As String)
        Me.Include = If(include, "")
        Me.Exclude = If(exclude, "")
        _incMasks = Tokens(Me.Include)
        _excMasks = Tokens(Me.Exclude)
    End Sub

    Friend Shared Function Tokens(text As String) As List(Of String)
        Dim result As New List(Of String)()
        For Each tok In If(text, "").Split({" "c, ";"c, ","c}, StringSplitOptions.RemoveEmptyEntries Or StringSplitOptions.TrimEntries)
            If tok.IndexOfAny({"*"c, "?"c}) >= 0 Then
                result.Add(tok)
            ElseIf tok.StartsWith("."c) Then
                result.Add("*" & tok)
            ElseIf tok.Contains("."c) Then
                result.Add(tok)
            Else
                result.Add("*." & tok)
            End If
        Next
        Return result
    End Function

    Public ReadOnly Property Kind As String Implements IColourCondition.Kind
        Get
            Return "mask"
        End Get
    End Property

    Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
        Dim name = item.Name
        Return _incMasks.Any(Function(p) TcColorRules.Fits(p, name)) AndAlso Not _excMasks.Any(Function(p) TcColorRules.Fits(p, name))
    End Function

    Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
        Return New JsonObject() From {{"kind", "mask"}, {"include", Include}, {"exclude", Exclude}}
    End Function

End Class

' A MEDIA-CLASSIFICATION kind, named by its rule id ("kind.picture" ..); files only.
Public NotInheritable Class KindCondition
    Implements IColourCondition

    Public ReadOnly Property Value As String

    Public Sub New(value As String)
        Me.Value = If(value, "")
    End Sub

    Public ReadOnly Property Kind As String Implements IColourCondition.Kind
        Get
            Return "kind"
        End Get
    End Property

    Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
        Return Not item.IsFolder AndAlso FileColorRules.KindOf(item.Name) = Value
    End Function

    Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
        Return New JsonObject() From {{"kind", "kind"}, {"value", Value}}
    End Function

End Class

' File attributes that must all be present: hidden, system, readonly, archive, folder, symlink.
Public NotInheritable Class AttributeCondition
    Implements IColourCondition

    Public Shared ReadOnly Names As String() = {"hidden", "system", "readonly", "archive", "folder", "symlink"}
    Public ReadOnly Property Flags As String
    Private ReadOnly _wanted As List(Of String)

    Public Sub New(flags As String)
        _wanted = If(flags, "").Split({","c, " "c, ";"c}, StringSplitOptions.RemoveEmptyEntries Or StringSplitOptions.TrimEntries).
            Select(Function(f) f.ToLowerInvariant()).Distinct().ToList()
        Me.Flags = String.Join(",", _wanted)
    End Sub

    Public ReadOnly Property Kind As String Implements IColourCondition.Kind
        Get
            Return "attr"
        End Get
    End Property

    Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
        If _wanted.Count = 0 Then Return False
        For Each f In _wanted
            Dim ok As Boolean
            Select Case f
                Case "hidden" : ok = (item.Attributes And FileAttributes.Hidden) <> 0
                Case "system" : ok = (item.Attributes And FileAttributes.System) <> 0
                Case "readonly" : ok = (item.Attributes And FileAttributes.ReadOnly) <> 0
                Case "archive" : ok = (item.Attributes And FileAttributes.Archive) <> 0
                Case "folder" : ok = item.IsFolder
                Case "symlink" : ok = (item.Attributes And FileAttributes.ReparsePoint) <> 0
                Case Else : ok = False
            End Select
            If Not ok Then Return False
        Next
        Return True
    End Function

    Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
        Return New JsonObject() From {{"kind", "attr"}, {"flags", Flags}}
    End Function

End Class

' Changed no longer than a given time ago (last hour, last day, or a custom duration); folders too.
Public NotInheritable Class AgeCondition
    Implements IColourCondition

    Public ReadOnly Property MaxAge As TimeSpan

    Public Sub New(maxAge As TimeSpan)
        Me.MaxAge = maxAge
    End Sub

    Public ReadOnly Property Kind As String Implements IColourCondition.Kind
        Get
            Return "age"
        End Get
    End Property

    Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
        Dim age = now - item.Modified
        Return age >= TimeSpan.Zero AndAlso age <= MaxAge
    End Function

    Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
        Return New JsonObject() From {{"kind", "age"}, {"seconds", CLng(MaxAge.TotalSeconds)}}
    End Function

End Class

' A stored condition of a type this build does not know: kept for the file round trip, never matches.
Friend NotInheritable Class UnknownCondition
    Implements IColourCondition

    Private ReadOnly _raw As JsonObject

    Public Sub New(raw As JsonObject)
        _raw = DirectCast(raw.DeepClone(), JsonObject)
    End Sub

    Public ReadOnly Property Kind As String Implements IColourCondition.Kind
        Get
            Return ColourConditions.Str(_raw, "kind")
        End Get
    End Property

    Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
        Return False
    End Function

    Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
        Return DirectCast(_raw.DeepClone(), JsonObject)
    End Function

End Class

Public NotInheritable Class ColourRuleEntry

    Public Const OriginDefault As String = "default"
    Public Const OriginTc As String = "tc"
    Public Const OriginUser As String = "user"

    Public Property Id As String
    Public Property Enabled As Boolean = True
    Public Property Name As String = ""
    ' The role a scheme names a colour for; what Classify returns.
    Public Property Slot As String = ""
    Public Property Origin As String = OriginUser
    Public ReadOnly Property Conditions As New List(Of IColourCondition)()

    ' All conditions hold; an entry with none colours nothing.
    Public Function Matches(item As PanelItem, now As DateTime) As Boolean
        Return Conditions.Count > 0 AndAlso Conditions.All(Function(c) c.Matches(item, now))
    End Function

    Friend Function ToJson() As JsonObject
        Dim o As New JsonObject() From {{"id", Id}, {"on", Enabled}, {"name", Name}, {"slot", Slot}, {"origin", Origin}}
        Dim list As New JsonArray()
        For Each c In Conditions
            list.Add(c.ToJson())
        Next
        o("conditions") = list
        Return o
    End Function

    Friend Shared Function FromJson(o As JsonObject) As ColourRuleEntry
        Dim id = ColourConditions.Str(o, "id")
        If id.Length = 0 Then Return Nothing
        Dim e As New ColourRuleEntry() With {
            .Id = id, .Name = ColourConditions.Str(o, "name"), .Slot = ColourConditions.Str(o, "slot"),
            .Origin = If(ColourConditions.Str(o, "origin").Length > 0, ColourConditions.Str(o, "origin"), OriginUser)}
        Dim onNode = TryCast(o("on"), JsonValue)
        Dim flag As Boolean = True
        e.Enabled = If(onNode IsNot Nothing AndAlso onNode.TryGetValue(flag), flag, True)
        Dim list = TryCast(o("conditions"), JsonArray)
        If list IsNot Nothing Then
            For Each c In list.OfType(Of JsonObject)()
                e.Conditions.Add(ColourConditions.FromJson(c))
            Next
        End If
        Return e
    End Function

End Class

Public NotInheritable Class ColourRuleList

    Public Const Setting As String = "colours.rules"
    ' The Total Commander rules (as stored) the list was last brought in line with.
    Public Const TcSeenSetting As String = "colours.rulesTcSeen"

    Public ReadOnly Property Entries As New List(Of ColourRuleEntry)()
    Public Property TcSeen As String = ""

    ' The shipped rules, top to bottom, ahead of anything the user adds.
    Public Shared Function Defaults() As ColourRuleList
        Dim list As New ColourRuleList()
        list.AddDefault("age.minutes", New AgeCondition(TimeSpan.FromMinutes(10)))
        list.AddDefault("age.hour", New AgeCondition(TimeSpan.FromHours(1)))
        list.AddDefault("age.day", New AgeCondition(TimeSpan.FromDays(1)))
        For Each id In FileColorRules.RuleIds.Where(Function(r) r.StartsWith("kind.", StringComparison.Ordinal))
            list.AddDefault(id, New KindCondition(id))
        Next
        Return list
    End Function

    Private Sub AddDefault(id As String, condition As IColourCondition)
        Dim e As New ColourRuleEntry() With {.Id = id, .Name = id, .Slot = id, .Origin = ColourRuleEntry.OriginDefault}
        e.Conditions.Add(condition)
        Entries.Add(e)
    End Sub

    Public Function Find(id As String) As ColourRuleEntry
        Return Entries.FirstOrDefault(Function(e) e.Id = id)
    End Function

    Public Function Add(entry As ColourRuleEntry) As ColourRuleEntry
        If String.IsNullOrEmpty(entry.Id) Then entry.Id = NewId()
        Entries.Add(entry)
        Return entry
    End Function

    Public Shared Function NewId() As String
        Return "user." & Guid.NewGuid().ToString("N").Substring(0, 8)
    End Function

    ' The first entry that colours the row, or Nothing. A rule of the scheme's colours applies only where the
    ' scheme names its slot; Total Commander entries carry their own colour and are tried only when asked.
    Public Function FirstMatch(item As PanelItem, now As DateTime, scheme As PanelScheme, includeTc As Boolean) As ColourRuleEntry
        For Each e In Entries
            If Not e.Enabled Then Continue For
            If e.Origin = ColourRuleEntry.OriginTc Then
                If Not includeTc Then Continue For
            ElseIf scheme Is Nothing OrElse Not scheme.Has(e.Slot) Then
                Continue For
            End If
            If e.Matches(item, now) Then Return e
        Next
        Return Nothing
    End Function

    Public Function Classify(item As PanelItem, now As DateTime, scheme As PanelScheme, includeTc As Boolean) As String
        Return FirstMatch(item, now, scheme, includeTc)?.Slot
    End Function

    ' Distinct column field ids referenced by enabled colour rules applicable to the active scheme.
    Public Function RequiredColumnFieldIds(scheme As PanelScheme, includeTc As Boolean) As IReadOnlyList(Of String)
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
        Dim result As New List(Of String)()
        For Each e In Entries
            If Not e.Enabled Then Continue For
            If e.Origin = ColourRuleEntry.OriginTc Then
                If Not includeTc Then Continue For
            ElseIf scheme Is Nothing OrElse Not scheme.Has(e.Slot) Then
                Continue For
            End If
            For Each c In e.Conditions.OfType(Of ColumnValueColourCondition)()
                If Not String.IsNullOrWhiteSpace(c.FieldId) AndAlso seen.Add(c.FieldId) Then
                    result.Add(c.FieldId)
                End If
            Next
        Next
        Return result
    End Function

    ' The stored list, or Nothing when the settings hold none (an older build wrote them).
    Public Shared Function Read(file As SettingsStore.SettingsFile) As ColourRuleList
        Dim a = TryCast(file.GetNode(Setting), JsonArray)
        If a Is Nothing Then Return Nothing
        Dim list As New ColourRuleList() With {.TcSeen = If(file.GetString(TcSeenSetting, ""), "")}
        For Each o In a.OfType(Of JsonObject)()
            Dim e = ColourRuleEntry.FromJson(o)
            If e IsNot Nothing AndAlso list.Find(e.Id) Is Nothing Then list.Entries.Add(e)
        Next
        Return list
    End Function

    Public Sub Write(file As SettingsStore.SettingsFile)
        Dim a As New JsonArray()
        For Each e In Entries
            a.Add(e.ToJson())
        Next
        file.SetNode(Setting, a)
        file.SetString(TcSeenSetting, TcSeen)
    End Sub

    ' One-way and idempotent: brings the Total Commander entries in line with the stored rules. They sit at the
    ' top (as the rules did); user entries and the order of everything else stay. A second run changes nothing.
    Public Sub SyncTc(file As SettingsStore.SettingsFile)
        Dim node = file.GetNode(TcTakeover.RulesSetting)
        Dim current = If(node Is Nothing, "", node.ToJsonString())
        If current = TcSeen Then Return
        Entries.RemoveAll(Function(e) e.Origin = ColourRuleEntry.OriginTc)
        Entries.InsertRange(0, TcColorRules.ReadEntries(file))
        TcSeen = current
    End Sub

End Class
