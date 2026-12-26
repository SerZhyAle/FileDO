Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text.Json.Nodes
Imports System.Threading

' Core wiring helpers for the four open add-on kinds (place, column, viewer, action)
' over AddonChannel v1 (FILEDO-1532).

Public Module AddonProblemFormatter

    Public Function Format(reply As AddonReply, addonName As String, timeoutSeconds As Integer,
                           Optional lang As String = Nothing) As String
        Dim safeName = If(String.IsNullOrWhiteSpace(addonName), "Add-on", addonName)
        If reply Is Nothing Then Return String.Format(AddonTexts.T("addon.failed", lang), safeName)
        Select Case If(reply.ProblemCode, "")
            Case "addon.timeout"
                Return String.Format(AddonTexts.T("addon.timeout", lang), safeName, Math.Max(1, timeoutSeconds))
            Case "addon.died"
                Return String.Format(AddonTexts.T("addon.died", lang), safeName)
            Case "addon.start"
                Return String.Format(AddonTexts.T("addon.start", lang), safeName)
            Case "addon.version"
                Return String.Format(AddonTexts.T("addon.version", lang), safeName)
            Case "addon.failed"
                Return String.Format(AddonTexts.T("addon.failed", lang), safeName)
            Case "addon.stopped"
                Return AddonTexts.T("addon.stopped", lang)
            Case Else
                If Not String.IsNullOrEmpty(reply.Problem) Then Return reply.Problem
                Return String.Format(AddonTexts.T("addon.failed", lang), safeName)
        End Select
    End Function

End Module

Public Module AddonMatcher

    Public Function HasWildcard(extensions As IReadOnlyList(Of String)) As Boolean
        If extensions Is Nothing OrElse extensions.Count = 0 Then Return True
        Return extensions.Any(Function(e) String.Equals(AddonManifestLoader.NormalizeExtension(e), "*", StringComparison.Ordinal))
    End Function

    Public Function MatchesExtensions(filePath As String, extensions As IReadOnlyList(Of String)) As Boolean
        If extensions Is Nothing OrElse extensions.Count = 0 Then Return True
        If HasWildcard(extensions) Then Return True
        Dim ext As String
        Try
            ext = Path.GetExtension(If(filePath, "")).ToLowerInvariant()
        Catch
            Return False
        End Try
        If ext.Length = 0 Then Return False
        For Each candidate In extensions
            Dim norm = AddonManifestLoader.NormalizeExtension(candidate)
            If norm.Length > 0 AndAlso String.Equals(ext, norm, StringComparison.OrdinalIgnoreCase) Then
                Return True
            End If
        Next
        Return False
    End Function

    Public Function ActionFitsContext(decl As AddonActionDecl, context As ActionContext) As Boolean
        If decl Is Nothing OrElse context Is Nothing Then Return False
        Dim scope = If(decl.Scope, "any").Trim().ToLowerInvariant()
        Dim items = If(context.Items, New List(Of PanelItem)())
        Select Case scope
            Case "file"
                Return items.Count >= 1 AndAlso items.All(Function(i) Not i.IsFolder AndAlso MatchesExtensions(i.Name, decl.Extensions))
            Case "folder"
                Return (items.Count >= 1 AndAlso items.All(Function(i) i.IsFolder)) OrElse
                       (items.Count = 0 AndAlso Not String.IsNullOrEmpty(context.Folder))
            Case "selection"
                Return items.Count >= 1 AndAlso
                       (HasWildcard(decl.Extensions) OrElse items.All(Function(i) Not i.IsFolder AndAlso MatchesExtensions(i.Name, decl.Extensions)))
            Case Else
                If items.Count = 0 Then
                    Return Not String.IsNullOrEmpty(context.Folder) AndAlso HasWildcard(decl.Extensions)
                End If
                Return HasWildcard(decl.Extensions) OrElse items.All(Function(i) Not i.IsFolder AndAlso MatchesExtensions(i.Name, decl.Extensions))
        End Select
    End Function

End Module

' Wraps one enabled open column add-on as an async batch column provider (FILEDO-1532).
Public NotInheritable Class AddonColumnProvider
    Implements IBatchColumnProvider

    Public Const Prefix As String = "addon."
    Private Const ProblemThrottleMs As Long = 2000

    Private ReadOnly _def As AddonDefinition
    Private ReadOnly _providerId As String
    Private ReadOnly _fields As List(Of ColumnFieldDef)
    Private ReadOnly _declsByName As Dictionary(Of String, AddonColumnDecl)
    Private ReadOnly _onProblem As Action(Of String, String)
    Private _lastProblemTick As Long = Long.MinValue

    Public Shared Function ProviderIdFor(addonId As String) As String
        Dim trimmed = If(addonId, "").Trim()
        If trimmed.StartsWith(Prefix, StringComparison.OrdinalIgnoreCase) Then Return trimmed
        Return Prefix & trimmed
    End Function

    Public Sub New(def As AddonDefinition, Optional onProblem As Action(Of String, String) = Nothing)
        If def Is Nothing Then Throw New ArgumentNullException(NameOf(def))
        _def = def
        _providerId = ProviderIdFor(def.Id)
        _onProblem = onProblem
        _fields = New List(Of ColumnFieldDef)()
        _declsByName = New Dictionary(Of String, AddonColumnDecl)(StringComparer.OrdinalIgnoreCase)
        For Each decl In def.Columns
            If decl Is Nothing OrElse String.IsNullOrWhiteSpace(decl.Id) Then Continue For
            Dim kind = ParseKind(decl.Type)
            Dim align = If(String.Equals(decl.Align, "right", StringComparison.OrdinalIgnoreCase), ColumnAlign.Right, ColumnAlign.Left)
            Dim width = DefaultWidth(kind)
            _fields.Add(New ColumnFieldDef(_providerId, decl.Id, "", decl.Name, kind, align, width, isAsync:=True, isStandard:=False))
            _declsByName(decl.Id) = decl
        Next
    End Sub

    Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
        Get
            Return _providerId
        End Get
    End Property

    Public ReadOnly Property IsAsync As Boolean Implements IColumnProvider.IsAsync
        Get
            Return True
        End Get
    End Property

    Public Function Fields() As IReadOnlyList(Of ColumnFieldDef) Implements IColumnProvider.Fields
        Return _fields
    End Function

    Public Function ReadValue(folder As String, item As PanelItem, fieldName As String,
                              culture As CultureInfo, options As LookOptions,
                              ct As CancellationToken) As ColumnValue Implements IColumnProvider.ReadValue
        If item Is Nothing OrElse item.IsParent Then Return ColumnValue.EmptyValue()
        Dim batch = ReadBatch(folder, {item}, {fieldName}, culture, options, ct)
        Dim perField As Dictionary(Of String, ColumnValue) = Nothing
        If batch IsNot Nothing AndAlso batch.TryGetValue(item.IdentityKey, perField) AndAlso perField IsNot Nothing Then
            Dim v As ColumnValue = Nothing
            If perField.TryGetValue(fieldName, v) Then Return v
        End If
        Return ColumnValue.EmptyValue()
    End Function

    Public Function ReadBatch(folder As String, items As IReadOnlyList(Of PanelItem),
                              fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                              options As LookOptions, ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) Implements IBatchColumnProvider.ReadBatch
        Dim result As New Dictionary(Of String, Dictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)
        If items Is Nothing OrElse items.Count = 0 OrElse fieldNames Is Nothing OrElse fieldNames.Count = 0 Then Return result

        Dim requestedDecls As New List(Of AddonColumnDecl)()
        For Each name In fieldNames
            Dim d As AddonColumnDecl = Nothing
            If name IsNot Nothing AndAlso _declsByName.TryGetValue(name, d) Then requestedDecls.Add(d)
        Next
        If requestedDecls.Count = 0 Then Return result

        Dim eligible As New List(Of Tuple(Of PanelItem, String))()
        For Each item In items
            If item Is Nothing OrElse item.IsParent Then Continue For
            Dim rowDict As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
            result(item.IdentityKey) = rowDict
            Dim fullPath = ResolveFullPath(folder, item)
            Dim matchesAny = False
            For Each d In requestedDecls
                If Not item.IsFolder AndAlso AddonMatcher.MatchesExtensions(fullPath, d.Extensions) Then
                    matchesAny = True
                Else
                    rowDict(d.Id) = ColumnValue.UnsupportedValue()
                End If
            Next
            If matchesAny Then
                eligible.Add(Tuple.Create(item, fullPath))
            End If
        Next

        If eligible.Count = 0 Then Return result
        ct.ThrowIfCancellationRequested()

        Dim host = AddonRegistry.HostOf(_def.Id)
        If host Is Nothing Then
            MarkAllEligible(result, eligible, requestedDecls, ColumnValue.InaccessibleValue())
            ReportProblem(String.Format(AddonTexts.T("addon.start"), _def.Name))
            Return result
        End If

        Dim pathsArr As New JsonArray()
        For Each pair In eligible
            pathsArr.Add(pair.Item2)
        Next
        Dim fieldsArr As New JsonArray()
        For Each d In requestedDecls
            fieldsArr.Add(d.Id)
        Next
        Dim payload As New JsonObject() From {
            {"paths", pathsArr},
            {"fields", fieldsArr}
        }
        If eligible.Count = 1 Then payload("path") = eligible(0).Item2

        Dim reply = host.RequestJson("columns", payload, host.EffectiveLimit(), Nothing, ct)
        ct.ThrowIfCancellationRequested()
        If Not reply.Ok Then
            MarkAllEligible(result, eligible, requestedDecls, ColumnValue.InaccessibleValue())
            Dim timeoutSecs = CInt(Math.Ceiling(host.EffectiveLimit().TotalSeconds))
            ReportProblem(AddonProblemFormatter.Format(reply, _def.Name, timeoutSecs))
            Return result
        End If

        Dim valuesObj = TryCast(reply.Answer?("values"), JsonObject)
        Dim ciLookup As New Dictionary(Of String, JsonObject)(StringComparer.OrdinalIgnoreCase)
        If valuesObj IsNot Nothing Then
            For Each kv In valuesObj
                Dim rowObj = TryCast(kv.Value, JsonObject)
                If rowObj IsNot Nothing AndAlso Not ciLookup.ContainsKey(kv.Key) Then
                    ciLookup(kv.Key) = rowObj
                End If
            Next
        End If

        Dim activeCulture = If(culture, CultureInfo.InvariantCulture)
        Dim opts = If(options, New LookOptions())
        For Each pair In eligible
            Dim item = pair.Item1
            Dim fullPath = pair.Item2
            Dim rowDict = result(item.IdentityKey)
            Dim rowObj As JsonObject = Nothing
            If valuesObj IsNot Nothing Then
                Dim directNode As JsonNode = Nothing
                If valuesObj.TryGetPropertyValue(fullPath, directNode) Then
                    rowObj = TryCast(directNode, JsonObject)
                End If
                If rowObj Is Nothing Then ciLookup.TryGetValue(fullPath, rowObj)
            End If
            For Each d In requestedDecls
                If rowDict.ContainsKey(d.Id) Then Continue For
                If rowObj Is Nothing Then
                    rowDict(d.Id) = ColumnValue.EmptyValue()
                    Continue For
                End If
                Dim cellNode As JsonNode = Nothing
                If Not rowObj.TryGetPropertyValue(d.Id, cellNode) OrElse cellNode Is Nothing Then
                    rowDict(d.Id) = ColumnValue.EmptyValue()
                Else
                    rowDict(d.Id) = ConvertCellValue(cellNode, ParseKind(d.Type), activeCulture, opts)
                End If
            Next
        Next

        Return result
    End Function

    Private Sub ReportProblem(problem As String)
        If _onProblem Is Nothing OrElse String.IsNullOrWhiteSpace(problem) Then Return
        Dim nowTick = Environment.TickCount64
        Dim prev = Interlocked.Read(_lastProblemTick)
        If prev <> Long.MinValue AndAlso nowTick - prev < ProblemThrottleMs Then Return
        Interlocked.Exchange(_lastProblemTick, nowTick)
        Try
            _onProblem.Invoke(_def.Id, problem)
        Catch
        End Try
    End Sub

    Private Shared Sub MarkAllEligible(result As Dictionary(Of String, Dictionary(Of String, ColumnValue)),
                                       eligible As List(Of Tuple(Of PanelItem, String)),
                                       requestedDecls As List(Of AddonColumnDecl),
                                       value As ColumnValue)
        For Each pair In eligible
            Dim rowDict = result(pair.Item1.IdentityKey)
            For Each d In requestedDecls
                If Not rowDict.ContainsKey(d.Id) Then rowDict(d.Id) = value
            Next
        Next
    End Sub

    Private Shared Function ResolveFullPath(folder As String, item As PanelItem) As String
        If Not String.IsNullOrEmpty(item.FullPath) Then Return item.FullPath
        If String.IsNullOrEmpty(folder) Then Return item.Name
        Try
            Return Path.Combine(folder, item.Name)
        Catch
            Return item.Name
        End Try
    End Function

    Private Shared Function ParseKind(rawType As String) As ColumnValueKind
        Select Case If(rawType, "").Trim().ToLowerInvariant()
            Case "number" : Return ColumnValueKind.Number
            Case "size" : Return ColumnValueKind.Size
            Case "date" : Return ColumnValueKind.DateTime
            Case Else : Return ColumnValueKind.Text
        End Select
    End Function

    Private Shared Function DefaultWidth(kind As ColumnValueKind) As Double
        Select Case kind
            Case ColumnValueKind.Number : Return 80
            Case ColumnValueKind.Size : Return 100
            Case ColumnValueKind.DateTime : Return 130
            Case Else : Return 120
        End Select
    End Function

    Private Shared Function ConvertCellValue(node As JsonNode, kind As ColumnValueKind,
                                             culture As CultureInfo, options As LookOptions) As ColumnValue
        Try
            Dim jv = TryCast(node, JsonValue)
            If jv Is Nothing Then
                Dim raw = node.ToJsonString()
                Return If(String.IsNullOrWhiteSpace(raw), ColumnValue.EmptyValue(), ColumnValue.FromText(raw))
            End If
            Select Case kind
                Case ColumnValueKind.Size
                    Dim bytes As Long
                    If jv.TryGetValue(Of Long)(bytes) Then
                        Return ColumnValue.FromSize(bytes, LookOptions.SizeText(bytes, options.Sizes, culture))
                    End If
                    Dim s = jv.ToString()
                    If Long.TryParse(s, NumberStyles.Integer, CultureInfo.InvariantCulture, bytes) Then
                        Return ColumnValue.FromSize(bytes, LookOptions.SizeText(bytes, options.Sizes, culture))
                    End If
                    Return If(String.IsNullOrEmpty(s), ColumnValue.EmptyValue(), ColumnValue.FromText(s))
                Case ColumnValueKind.Number
                    Dim num As Double
                    If jv.TryGetValue(Of Double)(num) Then
                        Return ColumnValue.FromNumber(num, num.ToString("G", culture))
                    End If
                    Dim intNum As Long
                    If jv.TryGetValue(Of Long)(intNum) Then
                        Return ColumnValue.FromNumber(CDbl(intNum), intNum.ToString("N0", culture))
                    End If
                    Dim s = jv.ToString()
                    If Double.TryParse(s, NumberStyles.Float, CultureInfo.InvariantCulture, num) Then
                        Return ColumnValue.FromNumber(num, s)
                    End If
                    Return If(String.IsNullOrEmpty(s), ColumnValue.EmptyValue(), ColumnValue.FromText(s))
                Case ColumnValueKind.DateTime
                    Dim ticks As Long
                    If jv.TryGetValue(Of Long)(ticks) AndAlso ticks > 0 Then
                        Dim dt = DateTime.FromFileTimeUtc(ticks).ToLocalTime()
                        Return ColumnValue.FromDate(dt, dt.ToString("g", LookOptions.DateCulture(culture, options.ShortYear)))
                    End If
                    Dim s = jv.ToString()
                    If String.IsNullOrWhiteSpace(s) Then Return ColumnValue.EmptyValue()
                    Dim parsed As DateTime
                    If DateTime.TryParse(s, CultureInfo.InvariantCulture, DateTimeStyles.AssumeLocal, parsed) Then
                        Return ColumnValue.FromDate(parsed, parsed.ToString("g", LookOptions.DateCulture(culture, options.ShortYear)))
                    End If
                    Return ColumnValue.FromText(s)
                Case Else
                    Dim s = jv.ToString()
                    Return If(String.IsNullOrEmpty(s), ColumnValue.EmptyValue(), ColumnValue.FromText(s))
            End Select
        Catch
            Return ColumnValue.EmptyValue()
        End Try
    End Function

End Class

Public Module AddonColumnSync

    Public Sub SyncRegistry(registry As ColumnProviderRegistry, Optional onProblem As Action(Of String, String) = Nothing)
        If registry Is Nothing Then Return
        For Each id In registry.ProviderIds()
            If id.StartsWith(AddonColumnProvider.Prefix, StringComparison.OrdinalIgnoreCase) Then
                registry.Unregister(id)
            End If
        Next
        For Each def In AddonRegistry.ByKind(AddonKind.Column)
            If (def.IsBuiltIn AndAlso Not def.IsStarter) OrElse def.Columns Is Nothing OrElse def.Columns.Count = 0 Then Continue For
            registry.Register(New AddonColumnProvider(def, onProblem))
        Next
    End Sub

End Module

Public NotInheritable Class AddonViewResult
    Public Property Ok As Boolean
    Public Property AddonId As String = ""
    Public Property AddonName As String = ""
    Public Property Format As String = "text"
    Public Property Title As String = ""
    Public Property Text As String = ""
    Public Property Problem As String = ""
    Public Property TimedOut As Boolean
    Public Property Crashed As Boolean
End Class

Public Module AddonViewerWiring

    Public Function FindViewerFor(filePath As String,
                                  Optional candidates As IReadOnlyList(Of AddonDefinition) = Nothing) As AddonDefinition
        If String.IsNullOrWhiteSpace(filePath) Then Return Nothing
        Dim pool = If(candidates, AddonRegistry.ByKind(AddonKind.Viewer))
        If pool Is Nothing OrElse pool.Count = 0 Then Return Nothing

        Dim valid = pool.Where(Function(d) d IsNot Nothing AndAlso Not d.IsBuiltIn AndAlso
                                           d.HasKind(AddonKind.Viewer) AndAlso
                                           d.Extensions IsNot Nothing AndAlso d.Extensions.Count > 0).
                         OrderBy(Function(d) d.Id, StringComparer.OrdinalIgnoreCase).ToList()

        Dim ext As String
        Try
            ext = Path.GetExtension(filePath).ToLowerInvariant()
        Catch
            ext = ""
        End Try

        If ext.Length > 0 Then
            For Each d In valid
                For Each e In d.Extensions
                    Dim norm = AddonManifestLoader.NormalizeExtension(e)
                    If norm <> "*" AndAlso String.Equals(norm, ext, StringComparison.OrdinalIgnoreCase) Then
                        Return d
                    End If
                Next
            Next
        End If

        For Each d In valid
            If AddonMatcher.HasWildcard(d.Extensions) Then Return d
        Next
        Return Nothing
    End Function

    Public Function RequestView(addonId As String, filePath As String, ct As CancellationToken,
                                Optional lang As String = Nothing) As AddonViewResult
        Dim host = AddonRegistry.HostOf(addonId)
        If host Is Nothing Then
            Return New AddonViewResult() With {
                .Ok = False,
                .AddonId = If(addonId, ""),
                .AddonName = If(addonId, ""),
                .Problem = String.Format(AddonTexts.T("addon.start", lang), If(addonId, "Add-on"))
            }
        End If
        Dim def = host.Definition
        Dim limit = host.EffectiveLimit()
        Dim reply = host.RequestJson("view", New JsonObject() From {{"path", If(filePath, "")}}, limit, Nothing, ct)
        If Not reply.Ok Then
            Return New AddonViewResult() With {
                .Ok = False,
                .AddonId = def.Id,
                .AddonName = def.Name,
                .TimedOut = reply.TimedOut,
                .Crashed = reply.Crashed,
                .Problem = AddonProblemFormatter.Format(reply, def.Name, CInt(Math.Ceiling(limit.TotalSeconds)), lang)
            }
        End If
        Dim format = If(reply.Answer?("format")?.ToString(), "text")
        Dim title = If(reply.Answer?("title")?.ToString(), "")
        If String.IsNullOrWhiteSpace(title) Then
            Try
                title = Path.GetFileName(If(filePath, ""))
            Catch
                title = If(filePath, "")
            End Try
        End If
        Dim text = If(reply.Answer?("text")?.ToString(), "")
        Return New AddonViewResult() With {
            .Ok = True,
            .AddonId = def.Id,
            .AddonName = def.Name,
            .Format = format,
            .Title = title,
            .Text = text
        }
    End Function

End Module

Public NotInheritable Class AddonActionResult
    Public Property Ok As Boolean
    Public Property AddonId As String = ""
    Public Property AddonName As String = ""
    Public Property ActionId As String = ""
    Public Property ActionName As String = ""
    Public Property Message As String = ""
    Public Property Refresh As Boolean
    Public Property Problem As String = ""
    Public Property TimedOut As Boolean
    Public Property Crashed As Boolean
End Class

Public Module AddonActionWiring

    Public Const ActionIdPrefix As String = "addon.act."

    Public Function CommandIdOf(addonId As String, actionId As String) As String
        Return ActionIdPrefix & If(addonId, "").Trim() & "." & If(actionId, "").Trim()
    End Function

    Public Function Execute(addonId As String, actionId As String, actionName As String,
                            paths As IList(Of String), folder As String, ct As CancellationToken,
                            Optional lang As String = Nothing) As AddonActionResult
        Dim host = AddonRegistry.HostOf(addonId)
        If host Is Nothing Then
            Return New AddonActionResult() With {
                .Ok = False,
                .AddonId = If(addonId, ""),
                .AddonName = If(addonId, ""),
                .ActionId = If(actionId, ""),
                .ActionName = If(actionName, ""),
                .Problem = String.Format(AddonTexts.T("addon.start", lang), If(addonId, "Add-on"))
            }
        End If
        Dim def = host.Definition
        Dim limit = host.EffectiveLimit()
        Dim pathsArr As New JsonArray()
        If paths IsNot Nothing Then
            For Each p In paths
                pathsArr.Add(p)
            Next
        End If
        Dim payload As New JsonObject() From {
            {"action", If(actionId, "")},
            {"folder", If(folder, "")},
            {"paths", pathsArr}
        }
        Dim reply = host.RequestJson("action", payload, limit, Nothing, ct)
        If Not reply.Ok Then
            Return New AddonActionResult() With {
                .Ok = False,
                .AddonId = def.Id,
                .AddonName = def.Name,
                .ActionId = If(actionId, ""),
                .ActionName = If(actionName, ""),
                .TimedOut = reply.TimedOut,
                .Crashed = reply.Crashed,
                .Problem = AddonProblemFormatter.Format(reply, def.Name, CInt(Math.Ceiling(limit.TotalSeconds)), lang)
            }
        End If
        Dim message = If(reply.Answer?("message")?.ToString(), "")
        Dim refresh = False
        Try
            Dim refreshNode = reply.Answer?("refresh")
            If refreshNode IsNot Nothing Then refresh = refreshNode.GetValue(Of Boolean)()
        Catch
            refresh = False
        End Try
        Return New AddonActionResult() With {
            .Ok = True,
            .AddonId = def.Id,
            .AddonName = def.Name,
            .ActionId = If(actionId, ""),
            .ActionName = If(actionName, ""),
            .Message = message,
            .Refresh = refresh
        }
    End Function

End Module
