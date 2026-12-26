Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.Globalization
Imports System.Threading

' Cancellable async background column-value filler (FILEDO-1524).
' Slow providers or network shares run strictly off the UI thread and cancel immediately on
' folder change, view change, or window close.
Public NotInheritable Class ColumnValueFiller
    Implements IDisposable

    Private Const MaxCachedRows As Integer = 10000
    Private Const BatchChunkSize As Integer = 32
    Private Const NotifyIntervalMs As Integer = 40

    Private ReadOnly _registry As ColumnProviderRegistry
    Private ReadOnly _cache As New ConcurrentDictionary(Of String, ConcurrentDictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)

    Private _cts As CancellationTokenSource
    Private _activeTask As Task = Task.CompletedTask
    Private _generation As Integer
    Private _busy As Integer

    Public Event ValuesReady As EventHandler(Of Integer)

    Public Sub New(registry As ColumnProviderRegistry)
        If registry Is Nothing Then Throw New ArgumentNullException(NameOf(registry))
        _registry = registry
    End Sub

    Public ReadOnly Property Generation As Integer
        Get
            Return Volatile.Read(_generation)
        End Get
    End Property

    Public ReadOnly Property IsBusy As Boolean
        Get
            Return Volatile.Read(_busy) <> 0
        End Get
    End Property

    Public Function TryGetValue(item As PanelItem, fieldId As String, ByRef value As ColumnValue) As Boolean
        value = Nothing
        If item Is Nothing OrElse String.IsNullOrEmpty(fieldId) Then Return False
        Dim rowValues As ConcurrentDictionary(Of String, ColumnValue) = Nothing
        If Not _cache.TryGetValue(item.IdentityKey, rowValues) Then Return False
        Return rowValues.TryGetValue(fieldId, value)
    End Function

    Public Sub BeginFill(folder As String, items As IReadOnlyList(Of PanelItem), view As ColumnViewDef,
                         topIndex As Integer, visibleCount As Integer,
                         culture As CultureInfo, options As LookOptions,
                         Optional extraFieldIds As IEnumerable(Of String) = Nothing)
        CancelInternal()
        If items Is Nothing OrElse items.Count = 0 Then Return
        Dim hasExtra = extraFieldIds IsNot Nothing AndAlso extraFieldIds.Any(Function(id) Not String.IsNullOrWhiteSpace(id))
        If view Is Nothing AndAlso Not hasExtra Then Return

        Dim byProvider As New Dictionary(Of IColumnProvider, List(Of ColumnFieldDef))()
        Dim addField = Sub(fieldId As String)
                           Dim field = ColumnValueEvaluator.ResolveFieldDef(_registry, fieldId)
                           If field Is Nothing Then Return
                           Dim provider = _registry.FindProviderForField(field.Id)
                           If provider Is Nothing OrElse Not (provider.IsAsync OrElse field.IsAsync) Then Return
                           Dim list As List(Of ColumnFieldDef) = Nothing
                           If Not byProvider.TryGetValue(provider, list) Then
                               list = New List(Of ColumnFieldDef)()
                               byProvider(provider) = list
                           End If
                           If Not list.Any(Function(existing) String.Equals(existing.Id, field.Id, StringComparison.OrdinalIgnoreCase)) Then
                               list.Add(field)
                           End If
                       End Sub
        If view IsNot Nothing Then
            For Each col In view.Columns
                addField(col.FieldId)
            Next
        End If
        If extraFieldIds IsNot Nothing Then
            For Each fid In extraFieldIds
                addField(fid)
            Next
        End If
        If byProvider.Count = 0 Then Return

        Dim ordered = OrderItemsVisibleFirst(items, topIndex, visibleCount)
        If ordered.Count = 0 Then Return

        Dim gen = Volatile.Read(_generation)
        Dim cts As New CancellationTokenSource()
        Dim previous = Interlocked.Exchange(_cts, cts)
        If previous IsNot Nothing Then
            previous.Cancel()
            previous.Dispose()
        End If
        Dim token = cts.Token
        Volatile.Write(_busy, 1)

        _activeTask = Task.Run(Sub() RunFill(gen, folder, ordered, byProvider, culture, options, token), token)
    End Sub

    Public Sub Cancel()
        CancelInternal()
    End Sub

    Private Sub CancelInternal()
        Interlocked.Increment(_generation)
        Dim previous = Interlocked.Exchange(_cts, Nothing)
        If previous IsNot Nothing Then
            Try
                previous.Cancel()
            Catch
            End Try
            previous.Dispose()
        End If
        _cache.Clear()
        Volatile.Write(_busy, 0)
    End Sub

    Public Async Function WaitForIdleAsync(timeoutMs As Integer) As Task(Of Boolean)
        Dim task = _activeTask
        If task Is Nothing OrElse task.IsCompleted Then Return True
        Dim completed = Await Task.WhenAny(task, Task.Delay(Math.Max(0, timeoutMs))).ConfigureAwait(False)
        Return completed Is task
    End Function

    Private Shared Function OrderItemsVisibleFirst(items As IReadOnlyList(Of PanelItem),
                                                   topIndex As Integer,
                                                   visibleCount As Integer) As List(Of PanelItem)
        Dim result As New List(Of PanelItem)(Math.Min(items.Count, MaxCachedRows))
        Dim startIdx = Math.Max(0, Math.Min(topIndex, items.Count))
        Dim endIdx = Math.Min(items.Count - 1, startIdx + Math.Max(1, visibleCount) - 1)
        For i = startIdx To endIdx
            If result.Count >= MaxCachedRows Then Return result
            Dim item = items(i)
            If item IsNot Nothing AndAlso Not item.IsParent Then result.Add(item)
        Next
        For i = 0 To items.Count - 1
            If i >= startIdx AndAlso i <= endIdx Then Continue For
            If result.Count >= MaxCachedRows Then Return result
            Dim item = items(i)
            If item IsNot Nothing AndAlso Not item.IsParent Then result.Add(item)
        Next
        Return result
    End Function

    Private Sub StoreValue(gen As Integer, token As CancellationToken, itemKey As String,
                           fieldId As String, value As ColumnValue)
        If token.IsCancellationRequested OrElse Volatile.Read(_generation) <> gen Then Return
        Dim rowDict = _cache.GetOrAdd(itemKey, Function(k) New ConcurrentDictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase))
        rowDict(fieldId) = If(value, ColumnValue.EmptyValue())
    End Sub

    Private Sub RunFill(gen As Integer, folder As String, ordered As List(Of PanelItem),
                        byProvider As Dictionary(Of IColumnProvider, List(Of ColumnFieldDef)),
                        culture As CultureInfo, options As LookOptions, token As CancellationToken)
        Dim lastNotify = Environment.TickCount64
        Dim dirty = False
        Try
            For Each pair In byProvider
                token.ThrowIfCancellationRequested()
                If Volatile.Read(_generation) <> gen Then Return
                Dim provider = pair.Key
                Dim fields = pair.Value
                Dim batchProvider = TryCast(provider, IBatchColumnProvider)
                If batchProvider IsNot Nothing Then
                    Dim fieldNames = fields.Select(Function(f) f.FieldName).ToList()
                    Dim fieldByName = fields.ToDictionary(Function(f) f.FieldName, Function(f) f.Id, StringComparer.OrdinalIgnoreCase)
                    Dim offset = 0
                    While offset < ordered.Count
                        token.ThrowIfCancellationRequested()
                        If Volatile.Read(_generation) <> gen Then Return
                        Dim count = Math.Min(BatchChunkSize, ordered.Count - offset)
                        Dim chunk = ordered.GetRange(offset, count)
                        offset += count
                        Dim batchResult As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) = Nothing
                        Try
                            batchResult = batchProvider.ReadBatch(folder, chunk, fieldNames, culture, options, token)
                        Catch ex As OperationCanceledException
                            Throw
                        Catch
                            batchResult = Nothing
                        End Try
                        If token.IsCancellationRequested OrElse Volatile.Read(_generation) <> gen Then Return
                        For Each item In chunk
                            Dim perField As Dictionary(Of String, ColumnValue) = Nothing
                            If batchResult IsNot Nothing AndAlso batchResult.TryGetValue(item.IdentityKey, perField) AndAlso perField IsNot Nothing Then
                                For Each f In fields
                                    Dim v As ColumnValue = Nothing
                                    If perField.TryGetValue(f.FieldName, v) Then
                                        StoreValue(gen, token, item.IdentityKey, f.Id, v)
                                    ElseIf perField.TryGetValue(f.Id, v) Then
                                        StoreValue(gen, token, item.IdentityKey, f.Id, v)
                                    Else
                                        StoreValue(gen, token, item.IdentityKey, f.Id, ColumnValue.EmptyValue())
                                    End If
                                Next
                            Else
                                For Each f In fields
                                    StoreValue(gen, token, item.IdentityKey, f.Id, ColumnValue.InaccessibleValue())
                                Next
                            End If
                            dirty = True
                        Next
                        Dim nowTick = Environment.TickCount64
                        If dirty AndAlso nowTick - lastNotify >= NotifyIntervalMs Then
                            lastNotify = nowTick
                            dirty = False
                            RaiseEvent ValuesReady(Me, gen)
                        End If
                    End While
                Else
                    For Each item In ordered
                        token.ThrowIfCancellationRequested()
                        If Volatile.Read(_generation) <> gen Then Return
                        For Each f In fields
                            token.ThrowIfCancellationRequested()
                            If Volatile.Read(_generation) <> gen Then Return
                            Dim v As ColumnValue
                            Try
                                v = provider.ReadValue(folder, item, f.FieldName, culture, options, token)
                            Catch ex As OperationCanceledException
                                Throw
                            Catch
                                v = ColumnValue.InaccessibleValue()
                            End Try
                            StoreValue(gen, token, item.IdentityKey, f.Id, v)
                            dirty = True
                        Next
                        Dim nowTick = Environment.TickCount64
                        If dirty AndAlso nowTick - lastNotify >= NotifyIntervalMs Then
                            lastNotify = nowTick
                            dirty = False
                            RaiseEvent ValuesReady(Me, gen)
                        End If
                    Next
                End If
            Next
        Catch ex As OperationCanceledException
            ' Expected when folder/view switches or window closes.
        Finally
            If Volatile.Read(_generation) = gen Then
                Volatile.Write(_busy, 0)
                If dirty AndAlso Not token.IsCancellationRequested Then
                    RaiseEvent ValuesReady(Me, gen)
                End If
            End If
        End Try
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        CancelInternal()
    End Sub
End Class
