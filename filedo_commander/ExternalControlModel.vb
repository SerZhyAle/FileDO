Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' The per-command access model for REMOTE-CONTROL 0.25 T3/T2/T5 (FILEDO-0789).
' Pure logic over the kit catalogue built from the verbs Commander declares
' (commander-commands.json via ExchangeCommands.Declared): no window, no I/O except
' the T5 log tail. Clamp rule (contract rule 10): a confirm: device verb never stores
' Always - RemoteControlGrantLevels.ClampFor caps it at Ask on every path below.
' Badges (WINDOW.md 0.25 section 4 T3): sum-none (no access), sum-safe (safe only),
' sum-all (every command at its highest grantable level), sum-custom (set by hand).
Public Module ExternalControlModel

    Public Const MixedToken As String = "mixed"
    Public Const RecentLogMaxLines As Integer = 20

    Public Enum BulkOp
        None
        Safe
        Ask
        Always
        Copy
    End Enum

    Public Enum PendingOutcome
        Pending
        Run
        Declined
    End Enum

    ' One T2 consent wait (contract rule 10): the target asked the person here and runs
    ' the command only on accept within 60 s, otherwise declined.
    Public NotInheritable Class PendingItem
        Public ReadOnly EntryId As String
        Public ReadOnly DeviceId As String
        Public ReadOnly DeviceName As String
        Public ReadOnly Verb As String
        Public ReadOnly ShownAt As DateTimeOffset

        Public Sub New(entryId As String, deviceId As String, deviceName As String, verb As String, shownAt As DateTimeOffset)
            Me.EntryId = entryId
            Me.DeviceId = deviceId
            Me.DeviceName = deviceName
            Me.Verb = verb
            Me.ShownAt = shownAt
        End Sub
    End Class

    ' The kit catalogue for the verbs Commander declares (4 base verbs confirm: grant,
    ' open-folder confirm: device). Version only feeds the run closures, which the
    ' catalogue never invokes.
    Public Function DeclaredCatalogue(version As String) As List(Of RemoteControlVerbInfo)
        Dim infos As New List(Of RemoteControlVerbInfo) From {
            New RemoteControlVerbInfo("commands", RemoteControlRisk.Safe, RemoteControlConfirm.Grant, New List(Of String) From {"lang"})
        }
        For Each h In ExchangeCommands.Declared(version, Nothing)
            Dim confirm = If(h.ConfirmOnDevice, RemoteControlConfirm.Device, RemoteControlConfirm.Grant)
            infos.Add(New RemoteControlVerbInfo(h.Name, MapRisk(h.Risk), confirm, h.Args.Select(Function(a) a.Name).ToList()))
        Next
        Return infos
    End Function

    Private Function MapRisk(risk As ExchangeKitCommandRisk) As RemoteControlRisk
        Return DirectCast([Enum].Parse(GetType(RemoteControlRisk), risk.ToString()), RemoteControlRisk)
    End Function

    Public Function LevelToken(level As RemoteControlGrantLevel) As String
        Return RemoteControlGrantLevels.Token(level)
    End Function

    Public Function VerbLevel(grant As RemoteControlGrant, verb As RemoteControlVerbInfo, catalogue As List(Of RemoteControlVerbInfo)) As RemoteControlGrantLevel
        Return grant.LevelFor(verb, catalogue)
    End Function

    ' The T3 summary badge for one controller.
    Public Function SummaryBadge(grant As RemoteControlGrant, catalogue As List(Of RemoteControlVerbInfo)) As String
        If grant Is Nothing OrElse Not grant.HasAnyGrant() Then Return "sum-none"
        Dim safeOnly = True
        Dim atMax = True
        For Each v In catalogue
            Dim level = grant.LevelFor(v, catalogue)
            If v.Risk = RemoteControlRisk.Safe Then
                If level <> RemoteControlGrantLevel.Always Then
                    safeOnly = False
                    atMax = False
                End If
            Else
                If level <> RemoteControlGrantLevel.NoAccess Then safeOnly = False
                If level <> RemoteControlGrantLevels.ClampFor(v.Confirm, RemoteControlGrantLevel.Always) Then atMax = False
            End If
            If level = RemoteControlGrantLevel.NoAccess Then atMax = False
        Next
        If safeOnly Then Return "sum-safe"
        If atMax Then Return "sum-all"
        Return "sum-custom"
    End Function

    ' The all-devices row: the shared level per verb, or "mixed" where listed devices differ.
    Public Function AggregateAllDevices(grants As IEnumerable(Of RemoteControlGrant), catalogue As List(Of RemoteControlVerbInfo)) As Dictionary(Of String, String)
        Dim rows As New Dictionary(Of String, String)(StringComparer.Ordinal)
        Dim list = If(grants, Array.Empty(Of RemoteControlGrant)()).ToList()
        If list.Count = 0 Then Return rows
        For Each v In catalogue
            Dim first = list(0).LevelFor(v, catalogue)
            Dim same = True
            For i = 1 To list.Count - 1
                If list(i).LevelFor(v, catalogue) <> first Then
                    same = False
                    Exit For
                End If
            Next
            rows(v.Name) = If(same, RemoteControlGrantLevels.Token(first), MixedToken)
        Next
        Return rows
    End Function

    ' row-basics: the four base verbs share one level, set together (contract rule 9).
    Public Function ApplyRowBasics(grant As RemoteControlGrant, level As RemoteControlGrantLevel, catalogue As List(Of RemoteControlVerbInfo)) As RemoteControlGrant
        Dim g = grant
        For Each v In catalogue
            If RemoteControlBaseVerbs.IsBaseVerb(v.Name) Then g = g.WithVerb(v, RemoteControlGrantLevels.ClampFor(v.Confirm, level), catalogue)
        Next
        Return g
    End Function

    ' Class-group level assignment, clamped per verb for confirm: device.
    Public Function ApplyClassLevel(grant As RemoteControlGrant, risk As RemoteControlRisk, level As RemoteControlGrantLevel, catalogue As List(Of RemoteControlVerbInfo)) As RemoteControlGrant
        Dim g = grant
        For Each v In catalogue
            If v.Risk = risk Then g = g.WithVerb(v, RemoteControlGrantLevels.ClampFor(v.Confirm, level), catalogue)
        Next
        Return g
    End Function

    ' The five bulk operations (WINDOW.md 0.25 section 4 T3).
    Public Function ApplyBulk(grant As RemoteControlGrant, op As BulkOp, catalogue As List(Of RemoteControlVerbInfo), Optional source As RemoteControlGrant = Nothing) As RemoteControlGrant
        Dim g = grant
        Select Case op
            Case BulkOp.None
                For Each v In catalogue
                    g = g.WithVerb(v, RemoteControlGrantLevel.NoAccess, catalogue)
                Next
            Case BulkOp.Safe
                g = g.WithSafeOnly(catalogue)
            Case BulkOp.Ask
                For Each v In catalogue
                    g = g.WithVerb(v, RemoteControlGrantLevel.Ask, catalogue)
                Next
            Case BulkOp.Always
                For Each v In catalogue
                    g = g.WithVerb(v, RemoteControlGrantLevels.ClampFor(v.Confirm, RemoteControlGrantLevel.Always), catalogue)
                Next
            Case BulkOp.Copy
                If source IsNot Nothing Then
                    For Each v In catalogue
                        g = g.WithVerb(v, RemoteControlGrantLevels.ClampFor(v.Confirm, source.LevelFor(v, catalogue)), catalogue)
                    Next
                End If
        End Select
        Return g
    End Function

    ' Applies one bulk across the listed devices; the result carries the changed
    ' (device, verb) count for the undo line (bulk-done).
    Public Function BulkApplyAll(settings As RemoteControlSettings, entryId As String, deviceIds As IEnumerable(Of String),
                                 op As BulkOp, catalogue As List(Of RemoteControlVerbInfo), Optional source As RemoteControlGrant = Nothing) As Tuple(Of RemoteControlSettings, Integer)
        Dim s = settings
        Dim changed = 0
        For Each deviceId In If(deviceIds, Array.Empty(Of String)())
            Dim before = s.Controller(entryId, deviceId)
            If before IsNot Nothing Then
                Dim after = ApplyBulk(before, op, catalogue, source)
                For Each v In catalogue
                    If before.LevelFor(v, catalogue) <> after.LevelFor(v, catalogue) Then changed += 1
                Next
                s = s.WithController(entryId, after)
            End If
        Next
        Return Tuple.Create(s, changed)
    End Function

    ' Returns the stored new-devices default template for entryId, or an empty all-no-access seed.
    Public Function NewDeviceTemplateOrEmpty(settings As RemoteControlSettings, entryId As String,
                                             catalogue As List(Of RemoteControlVerbInfo)) As RemoteControlGrant
        Dim tpl = If(settings, RemoteControlSettings.Off).NewDeviceTemplate(entryId)
        If tpl IsNot Nothing Then Return tpl
        Return RemoteControlGrant.EmptyController(RemoteControlSettings.NewDeviceTemplateDeviceId, "", "", catalogue)
    End Function

    ' Counts verb levels that differ between two grants across the given verbs.
    Public Function CountGrantChanges(beforeGrant As RemoteControlGrant, afterGrant As RemoteControlGrant,
                                      verbs As IEnumerable(Of RemoteControlVerbInfo),
                                      catalogue As List(Of RemoteControlVerbInfo)) As Integer
        Dim changed = 0
        For Each v In If(verbs, Array.Empty(Of RemoteControlVerbInfo)())
            If beforeGrant.LevelFor(v, catalogue) <> afterGrant.LevelFor(v, catalogue) Then changed += 1
        Next
        Return changed
    End Function

    ' REMOTE-CONTROL 0.26 / WINDOW.md 0.26 T3: sets every listed device and the local new-devices
    ' template to Always (clamping confirm: device to Ask). Returns updated settings and changed count.
    Public Function ApplyAllToAll(settings As RemoteControlSettings, entryId As String,
                                    listedDevices As IEnumerable(Of ExchangeDeviceRow),
                                    catalogue As List(Of RemoteControlVerbInfo)) As Tuple(Of RemoteControlSettings, Integer)
        Dim s = If(settings, RemoteControlSettings.Off)
        Dim changed = 0
        For Each row In If(listedDevices, Array.Empty(Of ExchangeDeviceRow)())
            If row Is Nothing OrElse String.IsNullOrEmpty(row.DeviceId) Then Continue For
            Dim before = s.Controller(entryId, row.DeviceId)
            Dim seed = If(before, RemoteControlGrant.EmptyController(row.DeviceId, "", row.Name, catalogue))
            Dim after = ApplyBulk(seed, BulkOp.Always, catalogue)
            changed += CountGrantChanges(seed, after, catalogue, catalogue)
            s = s.WithControllerOrDrop(entryId, after)
        Next
        Dim tplBefore = NewDeviceTemplateOrEmpty(s, entryId, catalogue)
        Dim tplAfter = ApplyBulk(tplBefore, BulkOp.Always, catalogue)
        changed += CountGrantChanges(tplBefore, tplAfter, catalogue, catalogue)
        s = s.WithNewDeviceTemplate(entryId, tplAfter)
        Return Tuple.Create(s, changed)
    End Function

    Private _undo As Tuple(Of RemoteControlSettings, Integer) = Nothing

    Public Sub RememberUndo(settings As RemoteControlSettings, changed As Integer)
        _undo = Tuple.Create(settings, changed)
    End Sub

    Public Function HasUndo() As Boolean
        Return _undo IsNot Nothing
    End Function

    Public Function TakeUndo() As Tuple(Of RemoteControlSettings, Integer)
        Dim u = _undo
        _undo = Nothing
        Return u
    End Function

    ' The non-safe classes a raise to Always would touch, for the single-question
    ' confirmation (bulk-always-body {class names}); kebab keys match class-* words.
    Public Function NonSafeAlwaysClasses(verbNames As IEnumerable(Of String), catalogue As List(Of RemoteControlVerbInfo)) As List(Of String)
        Dim found As New List(Of String)()
        For Each name In If(verbNames, Array.Empty(Of String)())
            Dim v = catalogue.FirstOrDefault(Function(c) String.Equals(c.Name, name, StringComparison.Ordinal))
            If v IsNot Nothing AndAlso v.Risk <> RemoteControlRisk.Safe Then
                Dim key = ClassKey(v.Risk)
                If Not found.Contains(key) Then found.Add(key)
            End If
        Next
        Return found
    End Function

    Public Function ClassKey(risk As RemoteControlRisk) As String
        Dim s = risk.ToString()
        Dim out = ""
        For i = 0 To s.Length - 1
            Dim ch = s.Chars(i)
            If i > 0 AndAlso Char.IsUpper(ch) Then out &= "-"
            out &= Char.ToLowerInvariant(ch)
        Next
        Return out
    End Function

    ' T2: seconds of the 60 s consent window left for a pending item (never negative).
    Public Function ConsentSecondsLeft(item As PendingItem, now As DateTimeOffset) As Integer
        Dim left = RemoteControlLimits.ConsentWindowSeconds - CInt((now - item.ShownAt).TotalSeconds)
        If left < 0 Then Return 0
        If left > RemoteControlLimits.ConsentWindowSeconds Then Return RemoteControlLimits.ConsentWindowSeconds
        Return left
    End Function

    ' T2: an accept inside the window runs; a decline, or anything after the window,
    ' resolves to declined without running anything (contract rule 10).
    Public Function ResolvePending(item As PendingItem, now As DateTimeOffset, accepted As Boolean?) As PendingOutcome
        If accepted.HasValue Then
            If accepted.Value AndAlso RemoteControlTime.ConsentWindowOpen(item.ShownAt, now) Then Return PendingOutcome.Run
            Return PendingOutcome.Declined
        End If
        If RemoteControlTime.ConsentWindowOpen(item.ShownAt, now) Then Return PendingOutcome.Pending
        Return PendingOutcome.Declined
    End Function

    ' T5: the last lines of the rule-11 log, newest first (at most maxLines).
    Public Function ReadRecentRequests(logPath As String, maxLines As Integer) As List(Of String)
        Dim rows As New List(Of String)()
        Try
            If String.IsNullOrEmpty(logPath) OrElse Not File.Exists(logPath) Then Return rows
            Dim lines = File.ReadAllLines(logPath)
            Dim take = Math.Min(Math.Max(maxLines, 0), lines.Length)
            For i = lines.Length - 1 To lines.Length - take Step -1
                rows.Add(lines(i))
            Next
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException
        End Try
        Return rows
    End Function

    Public Function RecentLogPath() As String
        Return ExchangeCommands.LogPath()
    End Function

End Module
