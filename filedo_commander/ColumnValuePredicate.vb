Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.Json.Nodes
Imports System.Threading
Imports System.Threading.Tasks

' Shared column-value operators, predicate evaluator, safe cancellable resolver, and editable
' colour-rule condition (FILEDO-1533). Pure WPF-free code shared by Search, Multi-rename, and
' FileColorRules so all three surfaces read the same registered column providers.

Public Module ColumnValueOperators

    Public Const ContainsOp As String = "contains"
    Public Const NotContainsOp As String = "not-contains"
    Public Const EqualsOp As String = "equals"
    Public Const NotEqualsOp As String = "not-equals"
    Public Const StartsWithOp As String = "starts-with"
    Public Const EndsWithOp As String = "ends-with"
    Public Const GreaterThanOp As String = "gt"
    Public Const GreaterOrEqualOp As String = "gte"
    Public Const LessThanOp As String = "lt"
    Public Const LessOrEqualOp As String = "lte"
    Public Const NonEmptyOp As String = "non-empty"
    Public Const EmptyOp As String = "empty"

    Public ReadOnly All As String() = {
        ContainsOp,
        NotContainsOp,
        EqualsOp,
        NotEqualsOp,
        StartsWithOp,
        EndsWithOp,
        GreaterThanOp,
        GreaterOrEqualOp,
        LessThanOp,
        LessOrEqualOp,
        NonEmptyOp,
        EmptyOp
    }

    Public Function IsValid(op As String) As Boolean
        Dim norm = Normalize(op)
        Return norm IsNot Nothing AndAlso norm.Length > 0
    End Function

    ' Returns "" when blank, the canonical lowercase operator when valid, or Nothing when unknown.
    Public Function Normalize(op As String) As String
        If String.IsNullOrWhiteSpace(op) Then Return ""
        Dim trimmed = op.Trim().ToLowerInvariant()
        For Each candidate In All
            If String.Equals(candidate, trimmed, StringComparison.Ordinal) Then Return candidate
        Next
        Return Nothing
    End Function

    Public Function RequiresValue(op As String) As Boolean
        Dim norm = Normalize(op)
        If norm Is Nothing OrElse norm.Length = 0 Then Return False
        Return norm <> NonEmptyOp AndAlso norm <> EmptyOp
    End Function

    Public Function DisplayLabel(op As String, Optional lang As String = Nothing) As String
        Dim norm = Normalize(op)
        If String.IsNullOrEmpty(norm) Then Return If(op, "")
        Return CommanderText.T("colop." & norm, lang)
    End Function

End Module

' JSON-serializable column-value predicate used by SearchQuery and SavedSearchStore.
Public NotInheritable Class ColumnValueCondition

    Public Property FieldId As String = ""
    Public Property Op As String = ColumnValueOperators.ContainsOp
    Public Property Value As String = ""

    Public Sub New()
    End Sub

    Public Sub New(fieldId As String, op As String, value As String)
        Me.FieldId = If(fieldId, "")
        Me.Op = If(op, ColumnValueOperators.ContainsOp)
        Me.Value = If(value, "")
    End Sub

    Public ReadOnly Property IsActive As Boolean
        Get
            Return Not String.IsNullOrWhiteSpace(FieldId)
        End Get
    End Property

    Public Function Clone() As ColumnValueCondition
        Return New ColumnValueCondition(FieldId, Op, Value)
    End Function

End Class

Public Module ColumnValueEvaluator

    Public Function ResolveFieldDef(registry As ColumnProviderRegistry, fieldId As String) As ColumnFieldDef
        If registry Is Nothing OrElse String.IsNullOrWhiteSpace(fieldId) Then Return Nothing
        Dim trimmed = fieldId.Trim()
        Dim found = registry.FindField(trimmed)
        If found IsNot Nothing Then Return found
        If Not trimmed.StartsWith("addon.", StringComparison.OrdinalIgnoreCase) Then
            found = registry.FindField("addon." & trimmed)
        End If
        Return found
    End Function

    Public Function TryParseNumberOrSize(raw As String, allowSizeSuffix As Boolean, ByRef value As Double) As Boolean
        value = 0
        If String.IsNullOrWhiteSpace(raw) Then Return False
        Dim text = raw.Trim()
        Dim multiplier = 1.0
        If allowSizeSuffix Then
            Dim upper = text.ToUpperInvariant()
            If upper.EndsWith("TB", StringComparison.Ordinal) Then
                multiplier = 1024.0 * 1024.0 * 1024.0 * 1024.0
                text = text.Substring(0, text.Length - 2).Trim()
            ElseIf upper.EndsWith("T", StringComparison.Ordinal) Then
                multiplier = 1024.0 * 1024.0 * 1024.0 * 1024.0
                text = text.Substring(0, text.Length - 1).Trim()
            ElseIf upper.EndsWith("GB", StringComparison.Ordinal) Then
                multiplier = 1024.0 * 1024.0 * 1024.0
                text = text.Substring(0, text.Length - 2).Trim()
            ElseIf upper.EndsWith("G", StringComparison.Ordinal) Then
                multiplier = 1024.0 * 1024.0 * 1024.0
                text = text.Substring(0, text.Length - 1).Trim()
            ElseIf upper.EndsWith("MB", StringComparison.Ordinal) Then
                multiplier = 1024.0 * 1024.0
                text = text.Substring(0, text.Length - 2).Trim()
            ElseIf upper.EndsWith("M", StringComparison.Ordinal) Then
                multiplier = 1024.0 * 1024.0
                text = text.Substring(0, text.Length - 1).Trim()
            ElseIf upper.EndsWith("KB", StringComparison.Ordinal) Then
                multiplier = 1024.0
                text = text.Substring(0, text.Length - 2).Trim()
            ElseIf upper.EndsWith("K", StringComparison.Ordinal) Then
                multiplier = 1024.0
                text = text.Substring(0, text.Length - 1).Trim()
            ElseIf upper.EndsWith("B", StringComparison.Ordinal) Then
                multiplier = 1.0
                text = text.Substring(0, text.Length - 1).Trim()
            End If
        End If
        If text.Length = 0 Then Return False
        Dim num = 0.0
        Dim styles = NumberStyles.Float Or NumberStyles.AllowThousands
        If Double.TryParse(text, styles, CultureInfo.InvariantCulture, num) OrElse
           Double.TryParse(text, styles, CultureInfo.CurrentCulture, num) Then
            value = num * multiplier
            Return Not Double.IsNaN(value) AndAlso Not Double.IsInfinity(value)
        End If
        Return False
    End Function

    Public Function TryParseDate(raw As String, ByRef value As DateTime, ByRef isDateOnly As Boolean) As Boolean
        value = DateTime.MinValue
        isDateOnly = False
        If String.IsNullOrWhiteSpace(raw) Then Return False
        Dim t = raw.Trim()
        If DateTime.TryParseExact(t, "yyyy-MM-dd", CultureInfo.InvariantCulture, DateTimeStyles.AssumeLocal, value) Then
            isDateOnly = True
            Return True
        End If
        If DateTime.TryParse(t, CultureInfo.InvariantCulture, DateTimeStyles.AssumeLocal, value) OrElse
           DateTime.TryParse(t, CultureInfo.CurrentCulture, DateTimeStyles.AssumeLocal, value) Then
            isDateOnly = (value.TimeOfDay = TimeSpan.Zero AndAlso Not t.Contains(":"c))
            Return True
        End If
        Return False
    End Function

    Public Function Evaluate(val As ColumnValue, kind As ColumnValueKind, op As String, expected As String) As Boolean
        Dim norm = ColumnValueOperators.Normalize(op)
        If String.IsNullOrEmpty(norm) Then Return False
        If val Is Nothing Then Return False
        If val.Outcome = ColumnValueOutcome.Empty Then Return norm = ColumnValueOperators.EmptyOp
        If val.Outcome <> ColumnValueOutcome.Available Then Return False

        Dim target = If(expected, "")
        Dim shown = If(val.DisplayText, "")
        Select Case norm
            Case ColumnValueOperators.NonEmptyOp
                Return Not String.IsNullOrWhiteSpace(shown)
            Case ColumnValueOperators.EmptyOp
                Return String.IsNullOrWhiteSpace(shown)
            Case ColumnValueOperators.ContainsOp
                Return shown.IndexOf(target, StringComparison.OrdinalIgnoreCase) >= 0
            Case ColumnValueOperators.NotContainsOp
                Return shown.IndexOf(target, StringComparison.OrdinalIgnoreCase) < 0
            Case ColumnValueOperators.StartsWithOp
                Return shown.StartsWith(target, StringComparison.OrdinalIgnoreCase)
            Case ColumnValueOperators.EndsWithOp
                Return shown.EndsWith(target, StringComparison.OrdinalIgnoreCase)
            Case ColumnValueOperators.EqualsOp, ColumnValueOperators.NotEqualsOp,
                 ColumnValueOperators.GreaterThanOp, ColumnValueOperators.GreaterOrEqualOp,
                 ColumnValueOperators.LessThanOp, ColumnValueOperators.LessOrEqualOp
                Dim isOrdering = (norm = ColumnValueOperators.GreaterThanOp OrElse norm = ColumnValueOperators.GreaterOrEqualOp OrElse
                                  norm = ColumnValueOperators.LessThanOp OrElse norm = ColumnValueOperators.LessOrEqualOp)
                Dim cmp As Integer
                If kind = ColumnValueKind.Size OrElse kind = ColumnValueKind.Number OrElse val.NumericValue.HasValue Then
                    Dim targetNum = 0.0
                    If TryParseNumberOrSize(target, kind = ColumnValueKind.Size, targetNum) AndAlso val.NumericValue.HasValue Then
                        Dim diff = val.NumericValue.Value - targetNum
                        cmp = If(Math.Abs(diff) <= 0.000001, 0, Math.Sign(diff))
                        Return CompareMatches(norm, cmp)
                    End If
                    If isOrdering Then Return False
                ElseIf kind = ColumnValueKind.DateTime OrElse val.DateValue.HasValue Then
                    Dim targetDate = DateTime.MinValue
                    Dim dateOnly = False
                    If TryParseDate(target, targetDate, dateOnly) AndAlso val.DateValue.HasValue Then
                        cmp = If(dateOnly, val.DateValue.Value.Date.CompareTo(targetDate.Date), val.DateValue.Value.CompareTo(targetDate))
                        Return CompareMatches(norm, cmp)
                    End If
                    If isOrdering Then Return False
                End If
                cmp = StringComparer.OrdinalIgnoreCase.Compare(shown, target)
                Return CompareMatches(norm, cmp)
            Case Else
                Return False
        End Select
    End Function

    Private Function CompareMatches(normOp As String, cmp As Integer) As Boolean
        Select Case normOp
            Case ColumnValueOperators.EqualsOp : Return cmp = 0
            Case ColumnValueOperators.NotEqualsOp : Return cmp <> 0
            Case ColumnValueOperators.GreaterThanOp : Return cmp > 0
            Case ColumnValueOperators.GreaterOrEqualOp : Return cmp >= 0
            Case ColumnValueOperators.LessThanOp : Return cmp < 0
            Case ColumnValueOperators.LessOrEqualOp : Return cmp <= 0
            Case Else : Return False
        End Select
    End Function

End Module

Public Module ColumnValueResolver

    Public Const DefaultTimeoutMs As Integer = 5000

    Public Function ReadOneSafe(registry As ColumnProviderRegistry, fieldId As String, folder As String,
                                item As PanelItem, culture As CultureInfo, options As LookOptions,
                                ct As CancellationToken, Optional timeoutMs As Integer = DefaultTimeoutMs) As ColumnValue
        ct.ThrowIfCancellationRequested()
        Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(registry, fieldId)
        If fieldDef Is Nothing OrElse item Is Nothing Then Return ColumnValue.UnsupportedValue()
        If Not registry.IsAsyncField(fieldDef.Id) Then
            Return registry.ResolveSync(fieldDef.Id, folder, item, culture, options)
        End If

        Using linked = CancellationTokenSource.CreateLinkedTokenSource(ct)
            If timeoutMs > 0 Then linked.CancelAfter(timeoutMs)
            Dim linkedToken = linked.Token
            Dim readTask = Task.Run(Function() registry.ResolveAsync(fieldDef.Id, folder, item, culture, options, linkedToken), linkedToken)
            Try
                If timeoutMs > 0 Then
                    If Not readTask.Wait(timeoutMs, ct) Then
                        linked.Cancel()
                        Return ColumnValue.InaccessibleValue()
                    End If
                Else
                    readTask.Wait(ct)
                End If
                If readTask.Status = TaskStatus.RanToCompletion Then
                    Return If(readTask.Result, ColumnValue.EmptyValue())
                End If
                Return ColumnValue.InaccessibleValue()
            Catch ex As OperationCanceledException
                linked.Cancel()
                If ct.IsCancellationRequested Then Throw
                Return ColumnValue.InaccessibleValue()
            Catch ex As AggregateException
                linked.Cancel()
                If ct.IsCancellationRequested Then Throw New OperationCanceledException(ct)
                Return ColumnValue.InaccessibleValue()
            Catch
                linked.Cancel()
                Return ColumnValue.InaccessibleValue()
            End Try
        End Using
    End Function

    Public Function ReadBatchSafe(registry As ColumnProviderRegistry, fieldIds As IEnumerable(Of String),
                                  folder As String, items As IReadOnlyList(Of PanelItem),
                                  culture As CultureInfo, options As LookOptions,
                                  ct As CancellationToken, Optional timeoutMs As Integer = DefaultTimeoutMs) As Dictionary(Of String, Dictionary(Of String, ColumnValue))
        Dim result As New Dictionary(Of String, Dictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)
        If items Is Nothing OrElse items.Count = 0 OrElse fieldIds Is Nothing Then Return result

        Dim requestedList = fieldIds.Where(Function(f) Not String.IsNullOrWhiteSpace(f)).
                                     Select(Function(f) f.Trim()).
                                     Distinct(StringComparer.OrdinalIgnoreCase).ToList()
        If requestedList.Count = 0 Then Return result

        For Each item In items
            If item IsNot Nothing AndAlso Not result.ContainsKey(item.IdentityKey) Then
                result(item.IdentityKey) = New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
            End If
        Next

        Dim asyncByProvider As New Dictionary(Of IColumnProvider, List(Of Tuple(Of String, ColumnFieldDef)))()
        For Each reqId In requestedList
            ct.ThrowIfCancellationRequested()
            Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(registry, reqId)
            If fieldDef Is Nothing Then
                For Each item In items
                    If item Is Nothing Then Continue For
                    result(item.IdentityKey)(reqId) = ColumnValue.UnsupportedValue()
                Next
                Continue For
            End If
            If Not registry.IsAsyncField(fieldDef.Id) Then
                For Each item In items
                    If item Is Nothing Then Continue For
                    Dim val = registry.ResolveSync(fieldDef.Id, folder, item, culture, options)
                    Dim row = result(item.IdentityKey)
                    row(reqId) = val
                    row(fieldDef.Id) = val
                Next
                Continue For
            End If
            Dim provider = registry.FindProviderForField(fieldDef.Id)
            If provider Is Nothing Then
                For Each item In items
                    If item Is Nothing Then Continue For
                    Dim row = result(item.IdentityKey)
                    row(reqId) = ColumnValue.UnsupportedValue()
                    row(fieldDef.Id) = ColumnValue.UnsupportedValue()
                Next
                Continue For
            End If
            Dim group As List(Of Tuple(Of String, ColumnFieldDef)) = Nothing
            If Not asyncByProvider.TryGetValue(provider, group) Then
                group = New List(Of Tuple(Of String, ColumnFieldDef))()
                asyncByProvider(provider) = group
            End If
            group.Add(Tuple.Create(reqId, fieldDef))
        Next

        Dim activeCulture = If(culture, CultureInfo.InvariantCulture)
        Dim activeOptions = If(options, New LookOptions())
        For Each pair In asyncByProvider
            ct.ThrowIfCancellationRequested()
            Dim provider = pair.Key
            Dim pairs = pair.Value
            Dim batchProvider = TryCast(provider, IBatchColumnProvider)
            If batchProvider IsNot Nothing Then
                Dim fieldNames = pairs.Select(Function(p) p.Item2.FieldName).Distinct(StringComparer.OrdinalIgnoreCase).ToList()
                Dim batchMap As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) = Nothing
                Using linked = CancellationTokenSource.CreateLinkedTokenSource(ct)
                    If timeoutMs > 0 Then linked.CancelAfter(timeoutMs)
                    Dim linkedToken = linked.Token
                    Dim batchTask = Task.Run(Function() batchProvider.ReadBatch(folder, items, fieldNames, activeCulture, activeOptions, linkedToken), linkedToken)
                    Try
                        If timeoutMs > 0 Then
                            If batchTask.Wait(timeoutMs, ct) AndAlso batchTask.Status = TaskStatus.RanToCompletion Then
                                batchMap = batchTask.Result
                            ElseIf Not batchTask.IsCompleted Then
                                linked.Cancel()
                            End If
                        Else
                            batchTask.Wait(ct)
                            If batchTask.Status = TaskStatus.RanToCompletion Then batchMap = batchTask.Result
                        End If
                    Catch ex As OperationCanceledException
                        linked.Cancel()
                        If ct.IsCancellationRequested Then Throw
                        batchMap = Nothing
                    Catch ex As AggregateException
                        linked.Cancel()
                        If ct.IsCancellationRequested Then Throw New OperationCanceledException(ct)
                        batchMap = Nothing
                    Catch
                        linked.Cancel()
                        batchMap = Nothing
                    End Try
                End Using

                For Each item In items
                    If item Is Nothing Then Continue For
                    Dim row = result(item.IdentityKey)
                    Dim perField As Dictionary(Of String, ColumnValue) = Nothing
                    If batchMap IsNot Nothing Then batchMap.TryGetValue(item.IdentityKey, perField)
                    For Each reqPair In pairs
                        Dim reqId = reqPair.Item1
                        Dim fieldDef = reqPair.Item2
                        Dim val As ColumnValue = Nothing
                        If batchMap Is Nothing Then
                            val = ColumnValue.InaccessibleValue()
                        ElseIf perField IsNot Nothing Then
                            If Not perField.TryGetValue(fieldDef.FieldName, val) Then
                                perField.TryGetValue(fieldDef.Id, val)
                            End If
                            If val Is Nothing Then val = ColumnValue.EmptyValue()
                        Else
                            val = ColumnValue.EmptyValue()
                        End If
                        row(reqId) = val
                        row(fieldDef.Id) = val
                    Next
                Next
            Else
                For Each item In items
                    If item Is Nothing Then Continue For
                    Dim row = result(item.IdentityKey)
                    For Each reqPair In pairs
                        ct.ThrowIfCancellationRequested()
                        Dim val = ReadOneSafe(registry, reqPair.Item2.Id, folder, item, activeCulture, activeOptions, ct, timeoutMs)
                        row(reqPair.Item1) = val
                        row(reqPair.Item2.Id) = val
                    Next
                Next
            End If
        Next
        Return result
    End Function

End Module

' Thread-static non-blocking column lookup scope for FileColorRules.Classify -> ColumnValueColourCondition.Matches.
Public NotInheritable Class ColumnColourContext

    <ThreadStatic>
    Private Shared _lookup As Func(Of PanelItem, String, ColumnValue)

    <ThreadStatic>
    Private Shared _registry As ColumnProviderRegistry

    Private Sub New()
    End Sub

    Public Shared Function Use(lookup As Func(Of PanelItem, String, ColumnValue),
                               Optional registry As ColumnProviderRegistry = Nothing) As IDisposable
        Dim prevLookup = _lookup
        Dim prevRegistry = _registry
        _lookup = lookup
        _registry = registry
        Return New Scope(prevLookup, prevRegistry)
    End Function

    ' Non-blocking resolution: reads cached/supplied lookup or synchronous providers only.
    Public Shared Function Resolve(item As PanelItem, fieldId As String, ByRef kind As ColumnValueKind) As ColumnValue
        kind = ColumnValueKind.Text
        If item Is Nothing OrElse String.IsNullOrWhiteSpace(fieldId) Then Return ColumnValue.EmptyValue()
        Dim fieldDef = ColumnValueEvaluator.ResolveFieldDef(_registry, fieldId)
        If fieldDef IsNot Nothing Then kind = fieldDef.Kind
        Dim canonicalId = If(fieldDef IsNot Nothing, fieldDef.Id, fieldId.Trim())

        Dim lookup = _lookup
        If lookup IsNot Nothing Then
            Try
                Dim val = lookup(item, canonicalId)
                If val Is Nothing AndAlso Not String.Equals(canonicalId, fieldId, StringComparison.OrdinalIgnoreCase) Then
                    val = lookup(item, fieldId)
                End If
                If val IsNot Nothing Then Return val
            Catch
                Return ColumnValue.InaccessibleValue()
            End Try
        End If

        Dim registry = _registry
        If registry IsNot Nothing AndAlso fieldDef IsNot Nothing AndAlso Not registry.IsAsyncField(fieldDef.Id) Then
            Return registry.ResolveSync(fieldDef.Id, "", item, CultureInfo.CurrentCulture, New LookOptions())
        End If
        Return ColumnValue.PendingValue()
    End Function

    Private NotInheritable Class Scope
        Implements IDisposable

        Private ReadOnly _prevLookup As Func(Of PanelItem, String, ColumnValue)
        Private ReadOnly _prevRegistry As ColumnProviderRegistry
        Private _disposed As Boolean

        Public Sub New(prevLookup As Func(Of PanelItem, String, ColumnValue),
                       prevRegistry As ColumnProviderRegistry)
            _prevLookup = prevLookup
            _prevRegistry = prevRegistry
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            If _disposed Then Return
            _disposed = True
            _lookup = _prevLookup
            _registry = _prevRegistry
        End Sub
    End Class

End Class

' Editable file colour condition matching a registered column value without blocking the UI thread.
Public NotInheritable Class ColumnValueColourCondition
    Implements IColourCondition

    Public Const KindName As String = "column"

    Public ReadOnly Property FieldId As String
    Public ReadOnly Property Op As String
    Public ReadOnly Property Value As String

    Public Sub New(fieldId As String, op As String, value As String)
        Me.FieldId = If(fieldId, "").Trim()
        Dim norm = ColumnValueOperators.Normalize(op)
        Me.Op = If(String.IsNullOrEmpty(norm), ColumnValueOperators.ContainsOp, norm)
        Me.Value = If(value, "")
    End Sub

    Public ReadOnly Property Kind As String Implements IColourCondition.Kind
        Get
            Return KindName
        End Get
    End Property

    Public Function Matches(item As PanelItem, now As DateTime) As Boolean Implements IColourCondition.Matches
        Try
            Dim kind = ColumnValueKind.Text
            Dim val = ColumnColourContext.Resolve(item, FieldId, kind)
            Return ColumnValueEvaluator.Evaluate(val, kind, Op, Value)
        Catch
            Return False
        End Try
    End Function

    Public Function ToJson() As JsonObject Implements IColourCondition.ToJson
        Return New JsonObject() From {
            {"kind", KindName},
            {"field", FieldId},
            {"op", Op},
            {"value", Value}
        }
    End Function

    Public Shared Function FromJson(o As JsonObject) As IColourCondition
        If o Is Nothing Then Return Nothing
        Dim field = ColourConditions.Str(o, "field").Trim()
        Dim normOp = ColumnValueOperators.Normalize(ColourConditions.Str(o, "op"))
        If field.Length = 0 OrElse String.IsNullOrEmpty(normOp) Then Return Nothing
        Return New ColumnValueColourCondition(field, normOp, ColourConditions.Str(o, "value"))
    End Function

End Class
