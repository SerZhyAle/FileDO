Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Runtime.InteropServices
Imports System.Text.Json.Nodes
Imports System.Threading

' Column view data model, provider registry, all 14 named owner views, and per-view persistence (FILEDO-1524).
' Pure data with no WPF types so the self-test and future providers (P02/P03/P08/P09) reuse it directly.

Public Enum ColumnAlign
    Left = 0
    Right = 1
End Enum

Public Enum ColumnValueKind
    Text = 0
    Number = 1
    Size = 2
    [DateTime] = 3
End Enum

Public Enum ColumnValueOutcome
    Available = 0
    Empty = 1
    Unsupported = 2
    Inaccessible = 3
    Pending = 4
End Enum

Public NotInheritable Class ColumnValue
    Public ReadOnly Property Outcome As ColumnValueOutcome
    Public ReadOnly Property DisplayText As String
    Public ReadOnly Property SortText As String
    Public ReadOnly Property NumericValue As Double?
    Public ReadOnly Property DateValue As DateTime?

    Private Sub New(outcome As ColumnValueOutcome, displayText As String, sortText As String,
                    Optional numericValue As Double? = Nothing, Optional dateValue As DateTime? = Nothing)
        Me.Outcome = outcome
        Me.DisplayText = If(displayText, "")
        Me.SortText = If(sortText, "")
        Me.NumericValue = numericValue
        Me.DateValue = dateValue
    End Sub

    Public ReadOnly Property IsAvailable As Boolean
        Get
            Return Outcome = ColumnValueOutcome.Available
        End Get
    End Property

    Public Shared Function FromText(text As String, Optional sortText As String = Nothing) As ColumnValue
        If String.IsNullOrEmpty(text) Then Return EmptyValue()
        Return New ColumnValue(ColumnValueOutcome.Available, text, If(sortText, text))
    End Function

    Public Shared Function FromNumber(value As Double, Optional displayText As String = Nothing) As ColumnValue
        Dim shown = If(displayText, value.ToString("G", CultureInfo.InvariantCulture))
        Return New ColumnValue(ColumnValueOutcome.Available, shown, shown, numericValue:=value)
    End Function

    Public Shared Function FromSize(bytes As Long, displayText As String) As ColumnValue
        Return New ColumnValue(ColumnValueOutcome.Available, If(displayText, bytes.ToString("N0", CultureInfo.InvariantCulture)),
                               bytes.ToString(CultureInfo.InvariantCulture), numericValue:=CDbl(bytes))
    End Function

    Public Shared Function FromDate(value As DateTime, displayText As String) As ColumnValue
        If value = DateTime.MinValue Then Return EmptyValue()
        Return New ColumnValue(ColumnValueOutcome.Available, If(displayText, value.ToString("g", CultureInfo.InvariantCulture)),
                               value.ToString("O", CultureInfo.InvariantCulture), dateValue:=value)
    End Function

    Public Shared Function EmptyValue() As ColumnValue
        Return CachedEmpty
    End Function

    Public Shared Function UnsupportedValue() As ColumnValue
        Return CachedUnsupported
    End Function

    Public Shared Function InaccessibleValue() As ColumnValue
        Return CachedInaccessible
    End Function

    Public Shared Function PendingValue() As ColumnValue
        Return CachedPending
    End Function

    Private Shared ReadOnly CachedEmpty As New ColumnValue(ColumnValueOutcome.Empty, "", "")
    Private Shared ReadOnly CachedUnsupported As New ColumnValue(ColumnValueOutcome.Unsupported, "", "")
    Private Shared ReadOnly CachedInaccessible As New ColumnValue(ColumnValueOutcome.Inaccessible, "", "")
    Private Shared ReadOnly CachedPending As New ColumnValue(ColumnValueOutcome.Pending, "", "")

    ' Compares two values for sorting. Available values precede empty/unsupported/inaccessible/pending values.
    Public Shared Function Compare(a As ColumnValue, b As ColumnValue, kind As ColumnValueKind) As Integer
        Dim aOk = (a IsNot Nothing AndAlso a.Outcome = ColumnValueOutcome.Available)
        Dim bOk = (b IsNot Nothing AndAlso b.Outcome = ColumnValueOutcome.Available)
        If Not aOk AndAlso Not bOk Then Return 0
        If Not aOk Then Return 1
        If Not bOk Then Return -1

        Select Case kind
            Case ColumnValueKind.Number, ColumnValueKind.Size
                If a.NumericValue.HasValue AndAlso b.NumericValue.HasValue Then
                    Return a.NumericValue.Value.CompareTo(b.NumericValue.Value)
                End If
                If a.NumericValue.HasValue Then Return -1
                If b.NumericValue.HasValue Then Return 1
            Case ColumnValueKind.DateTime
                If a.DateValue.HasValue AndAlso b.DateValue.HasValue Then
                    Return a.DateValue.Value.CompareTo(b.DateValue.Value)
                End If
                If a.DateValue.HasValue Then Return -1
                If b.DateValue.HasValue Then Return 1
        End Select
        Return StrCmpLogicalW(a.SortText, b.SortText)
    End Function

    <DllImport("shlwapi.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function StrCmpLogicalW(psz1 As String, psz2 As String) As Integer
    End Function
End Class

Public NotInheritable Class ColumnFieldDef
    Public ReadOnly Property Id As String
    Public ReadOnly Property ProviderId As String
    Public ReadOnly Property FieldName As String
    Public ReadOnly Property HeaderKey As String
    Public ReadOnly Property HeaderText As String
    Public ReadOnly Property Kind As ColumnValueKind
    Public ReadOnly Property Align As ColumnAlign
    Public ReadOnly Property DefaultWidthDips As Double
    Public ReadOnly Property IsAsync As Boolean
    Public ReadOnly Property IsStandard As Boolean

    Public Sub New(providerId As String, fieldName As String, headerKey As String, headerText As String,
                   kind As ColumnValueKind, align As ColumnAlign, defaultWidthDips As Double,
                   isAsync As Boolean, Optional isStandard As Boolean = False)
        If String.IsNullOrWhiteSpace(providerId) Then Throw New ArgumentException("Provider id is required.", NameOf(providerId))
        If String.IsNullOrWhiteSpace(fieldName) Then Throw New ArgumentException("Field name is required.", NameOf(fieldName))
        Me.ProviderId = providerId
        Me.FieldName = fieldName
        Me.Id = providerId & "." & fieldName
        Me.HeaderKey = If(headerKey, "")
        Me.HeaderText = If(headerText, "")
        Me.Kind = kind
        Me.Align = align
        Me.DefaultWidthDips = defaultWidthDips
        Me.IsAsync = isAsync
        Me.IsStandard = isStandard
    End Sub

    Public Function DisplayHeader(Optional lang As String = Nothing) As String
        If Not String.IsNullOrEmpty(HeaderKey) Then
            Dim translated = CommanderText.T(HeaderKey, lang)
            If translated <> HeaderKey Then Return translated
        End If
        If Not String.IsNullOrEmpty(HeaderText) Then Return HeaderText
        Return FieldName
    End Function
End Class

Public Interface IColumnProvider
    ReadOnly Property ProviderId As String
    ReadOnly Property IsAsync As Boolean
    Function Fields() As IReadOnlyList(Of ColumnFieldDef)
    Function ReadValue(folder As String, item As PanelItem, fieldName As String,
                       culture As CultureInfo, options As LookOptions,
                       ct As CancellationToken) As ColumnValue
End Interface

Public Interface IBatchColumnProvider
    Inherits IColumnProvider
    Function ReadBatch(folder As String, items As IReadOnlyList(Of PanelItem),
                       fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                       options As LookOptions, ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue))
End Interface

' Synchronous built-in provider exposing the four standard panel columns.
Public NotInheritable Class StandardColumnProvider
    Implements IColumnProvider

    Public Const Id As String = "std"
    Public Const NameField As String = "std.name"
    Public Const ExtField As String = "std.ext"
    Public Const SizeField As String = "std.size"
    Public Const ModifiedField As String = "std.modified"

    Private Shared ReadOnly _fields As ColumnFieldDef() = {
        New ColumnFieldDef(Id, "name", "col.name", "Name", ColumnValueKind.Text, ColumnAlign.Left, Double.NaN, False, True),
        New ColumnFieldDef(Id, "ext", "col.ext", "Ext", ColumnValueKind.Text, ColumnAlign.Left, Double.NaN, False, True),
        New ColumnFieldDef(Id, "size", "col.size", "Size", ColumnValueKind.Size, ColumnAlign.Right, Double.NaN, False, True),
        New ColumnFieldDef(Id, "modified", "col.date", "Date", ColumnValueKind.DateTime, ColumnAlign.Left, Double.NaN, False, True)
    }

    Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
        Get
            Return Id
        End Get
    End Property

    Public ReadOnly Property IsAsync As Boolean Implements IColumnProvider.IsAsync
        Get
            Return False
        End Get
    End Property

    Public Function Fields() As IReadOnlyList(Of ColumnFieldDef) Implements IColumnProvider.Fields
        Return _fields
    End Function

    Public Function ReadValue(folder As String, item As PanelItem, fieldName As String,
                              culture As CultureInfo, options As LookOptions,
                              ct As CancellationToken) As ColumnValue Implements IColumnProvider.ReadValue
        If item Is Nothing Then Return ColumnValue.EmptyValue()
        Dim activeCulture = If(culture, CultureInfo.InvariantCulture)
        Dim opts = If(options, New LookOptions())
        Select Case If(fieldName, "").ToLowerInvariant()
            Case "name"
                If item.IsParent Then Return ColumnValue.FromText("..")
                Return ColumnValue.FromText(If(opts.ExtColumn, item.BaseName, item.Name), item.Name)
            Case "ext"
                If item.IsParent OrElse item.IsFolder OrElse String.IsNullOrEmpty(item.Ext) Then Return ColumnValue.EmptyValue()
                Return ColumnValue.FromText(item.Ext)
            Case "size"
                If item.IsParent Then Return ColumnValue.EmptyValue()
                If item.IsFolder Then Return ColumnValue.FromText(item.SizeText(activeCulture), "")
                Return ColumnValue.FromSize(item.Size, LookOptions.SizeText(item.Size, opts.Sizes, activeCulture))
            Case "modified"
                If item.IsParent OrElse item.Modified = DateTime.MinValue Then Return ColumnValue.EmptyValue()
                Dim dateCulture = LookOptions.DateCulture(activeCulture, opts.ShortYear)
                Return ColumnValue.FromDate(item.Modified, item.DateText(dateCulture))
            Case Else
                Return ColumnValue.UnsupportedValue()
        End Select
    End Function
End Class

' Thread-safe registry of column value providers and their declared fields.
Public NotInheritable Class ColumnProviderRegistry
    Private ReadOnly _gate As New Object()
    Private ReadOnly _providers As New Dictionary(Of String, IColumnProvider)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _fields As New Dictionary(Of String, ColumnFieldDef)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _fieldProviders As New Dictionary(Of String, IColumnProvider)(StringComparer.OrdinalIgnoreCase)

    Public Shared Function CreateDefault(Optional fileDoExeResolver As Func(Of String) = Nothing) As ColumnProviderRegistry
        Dim reg As New ColumnProviderRegistry()
        reg.Register(New StandardColumnProvider())
        reg.Register(New FileDoFactColumnProvider(fileDoExeResolver))
        reg.Register(New FactReaderColumnProvider())
        Return reg
    End Function

    Public Sub Register(provider As IColumnProvider)
        If provider Is Nothing Then Throw New ArgumentNullException(NameOf(provider))
        SyncLock _gate
            UnregisterUnlocked(provider.ProviderId)
            _providers(provider.ProviderId) = provider
            For Each f In provider.Fields()
                If f Is Nothing Then Continue For
                _fields(f.Id) = f
                _fieldProviders(f.Id) = provider
            Next
        End SyncLock
    End Sub

    Public Sub Unregister(providerId As String)
        If String.IsNullOrWhiteSpace(providerId) Then Return
        SyncLock _gate
            UnregisterUnlocked(providerId)
        End SyncLock
    End Sub

    Private Sub UnregisterUnlocked(providerId As String)
        If Not _providers.ContainsKey(providerId) Then Return
        _providers.Remove(providerId)
        For Each key In _fields.Where(Function(p) String.Equals(p.Value.ProviderId, providerId, StringComparison.OrdinalIgnoreCase)).Select(Function(p) p.Key).ToList()
            _fields.Remove(key)
            _fieldProviders.Remove(key)
        Next
    End Sub

    Public Function FindField(fieldId As String) As ColumnFieldDef
        If String.IsNullOrWhiteSpace(fieldId) Then Return Nothing
        SyncLock _gate
            Dim f As ColumnFieldDef = Nothing
            If _fields.TryGetValue(fieldId, f) Then Return f
            Return Nothing
        End SyncLock
    End Function

    Public Function FindProvider(providerId As String) As IColumnProvider
        If String.IsNullOrWhiteSpace(providerId) Then Return Nothing
        SyncLock _gate
            Dim p As IColumnProvider = Nothing
            If _providers.TryGetValue(providerId, p) Then Return p
            Return Nothing
        End SyncLock
    End Function

    Public Function ProviderIds() As IReadOnlyList(Of String)
        SyncLock _gate
            Return _providers.Keys.OrderBy(Function(k) k, StringComparer.OrdinalIgnoreCase).ToList()
        End SyncLock
    End Function

    Public Function FindProviderForField(fieldId As String) As IColumnProvider
        If String.IsNullOrWhiteSpace(fieldId) Then Return Nothing
        SyncLock _gate
            Dim p As IColumnProvider = Nothing
            If _fieldProviders.TryGetValue(fieldId, p) Then Return p
            Return Nothing
        End SyncLock
    End Function

    Public Function AllFields() As IReadOnlyList(Of ColumnFieldDef)
        SyncLock _gate
            Return _fields.Values.OrderBy(Function(f) f.Id, StringComparer.OrdinalIgnoreCase).ToList()
        End SyncLock
    End Function

    Public Function IsAsyncField(fieldId As String) As Boolean
        If String.IsNullOrWhiteSpace(fieldId) Then Return False
        SyncLock _gate
            Dim f As ColumnFieldDef = Nothing
            If Not _fields.TryGetValue(fieldId, f) Then Return False
            Dim p As IColumnProvider = Nothing
            If _fieldProviders.TryGetValue(fieldId, p) Then Return p.IsAsync OrElse f.IsAsync
            Return f.IsAsync
        End SyncLock
    End Function

    Public Function ResolveSync(fieldId As String, folder As String, item As PanelItem,
                                culture As CultureInfo, options As LookOptions) As ColumnValue
        Dim field As ColumnFieldDef = Nothing
        Dim provider As IColumnProvider = Nothing
        SyncLock _gate
            If String.IsNullOrWhiteSpace(fieldId) OrElse Not _fields.TryGetValue(fieldId, field) OrElse Not _fieldProviders.TryGetValue(fieldId, provider) Then
                Return ColumnValue.EmptyValue()
            End If
        End SyncLock
        If provider.IsAsync OrElse field.IsAsync Then Return ColumnValue.PendingValue()
        Try
            Dim result = provider.ReadValue(folder, item, field.FieldName, culture, options, CancellationToken.None)
            Return If(result, ColumnValue.EmptyValue())
        Catch
            Return ColumnValue.InaccessibleValue()
        End Try
    End Function

    Public Function ResolveAsync(fieldId As String, folder As String, item As PanelItem,
                                 culture As CultureInfo, options As LookOptions,
                                 ct As CancellationToken) As ColumnValue
        ct.ThrowIfCancellationRequested()
        Dim field As ColumnFieldDef = Nothing
        Dim provider As IColumnProvider = Nothing
        SyncLock _gate
            If String.IsNullOrWhiteSpace(fieldId) OrElse Not _fields.TryGetValue(fieldId, field) OrElse Not _fieldProviders.TryGetValue(fieldId, provider) Then
                Return ColumnValue.EmptyValue()
            End If
        End SyncLock
        Try
            Dim result = provider.ReadValue(folder, item, field.FieldName, culture, options, ct)
            Return If(result, ColumnValue.EmptyValue())
        Catch ex As OperationCanceledException
            Throw
        Catch
            Return ColumnValue.InaccessibleValue()
        End Try
    End Function
End Class

' One column inside a column view definition.
Public NotInheritable Class ColumnSpec
    Public Property FieldId As String = ""
    Public Property TitleKey As String = ""
    Public Property Title As String = ""
    Public Property WidthDips As Double = Double.NaN
    Public Property Align As ColumnAlign = ColumnAlign.Left

    Public Sub New()
    End Sub

    Public Sub New(fieldId As String, Optional titleKey As String = "", Optional align As ColumnAlign = ColumnAlign.Left,
                   Optional widthDips As Double = Double.NaN, Optional title As String = "")
        Me.FieldId = If(fieldId, "")
        Me.TitleKey = If(titleKey, "")
        Me.Title = If(title, "")
        Me.Align = align
        Me.WidthDips = widthDips
    End Sub

    Public Function DisplayHeader(registry As ColumnProviderRegistry, Optional lang As String = Nothing) As String
        If Not String.IsNullOrEmpty(TitleKey) Then
            Dim translated = CommanderText.T(TitleKey, lang)
            If translated <> TitleKey Then Return translated
        End If
        If Not String.IsNullOrEmpty(Title) Then Return Title
        Dim field = registry?.FindField(FieldId)
        If field IsNot Nothing Then Return field.DisplayHeader(lang)
        Dim dot = FieldId.IndexOf("."c)
        Return If(dot >= 0 AndAlso dot < FieldId.Length - 1, FieldId.Substring(dot + 1), FieldId)
    End Function

    Public Function Clone() As ColumnSpec
        Return New ColumnSpec(FieldId, TitleKey, Align, WidthDips, Title)
    End Function

    Public Function ToJson() As JsonObject
        Dim o As New JsonObject()
        o("fieldId") = FieldId
        If Not String.IsNullOrEmpty(TitleKey) Then o("titleKey") = TitleKey
        If Not String.IsNullOrEmpty(Title) Then o("title") = Title
        If Not Double.IsNaN(WidthDips) AndAlso Not Double.IsInfinity(WidthDips) Then o("width") = Math.Round(WidthDips, 1)
        If Align = ColumnAlign.Right Then o("align") = "right"
        Return o
    End Function

    Public Shared Function FromJson(node As JsonNode) As ColumnSpec
        Dim o = TryCast(node, JsonObject)
        If o Is Nothing Then Return Nothing
        Dim fieldId = PanelTab.JsonText(o, "fieldId")
        If String.IsNullOrWhiteSpace(fieldId) Then Return Nothing
        Dim w = PanelTab.JsonNumber(o, "width", Double.NaN)
        If Not Double.IsNaN(w) AndAlso (w < 8 OrElse w > 4000) Then w = Double.NaN
        Dim align = If(String.Equals(PanelTab.JsonText(o, "align"), "right", StringComparison.OrdinalIgnoreCase), ColumnAlign.Right, ColumnAlign.Left)
        Return New ColumnSpec(fieldId.Trim(), If(PanelTab.JsonText(o, "titleKey"), ""), align, w, If(PanelTab.JsonText(o, "title"), ""))
    End Function
End Class

' One named column view definition with persisted per-view widths and sort state.
Public NotInheritable Class ColumnViewDef
    Public Property Id As String = ""
    Public Property Slot As Integer
    Public Property NameKey As String = ""
    Public Property CustomName As String = ""
    Public Property Shortcut As String = ""
    Public Property Visible As Boolean
    Public Property IsBuiltIn As Boolean
    Public Property Columns As New List(Of ColumnSpec)()
    Public Property SortFieldId As String = StandardColumnProvider.NameField
    Public Property SortDescending As Boolean
    Public Property Widths As New Dictionary(Of String, Double)(StringComparer.OrdinalIgnoreCase)

    Public Function DisplayName(Optional lang As String = Nothing) As String
        If Not String.IsNullOrEmpty(CustomName) Then Return CustomName
        If Not String.IsNullOrEmpty(NameKey) Then
            Dim translated = CommanderText.T(NameKey, lang)
            If translated <> NameKey Then Return translated
        End If
        Return Id
    End Function

    Public Function Clone() As ColumnViewDef
        Dim copy As New ColumnViewDef() With {
            .Id = Id,
            .Slot = Slot,
            .NameKey = NameKey,
            .CustomName = CustomName,
            .Shortcut = Shortcut,
            .Visible = Visible,
            .IsBuiltIn = IsBuiltIn,
            .SortFieldId = SortFieldId,
            .SortDescending = SortDescending,
            .Columns = Columns.Select(Function(c) c.Clone()).ToList(),
            .Widths = New Dictionary(Of String, Double)(Widths, StringComparer.OrdinalIgnoreCase)
        }
        Return copy
    End Function

    Public Function ToJson() As JsonObject
        Dim o As New JsonObject()
        o("id") = Id
        If Slot > 0 Then o("slot") = Slot
        If Not String.IsNullOrEmpty(NameKey) Then o("nameKey") = NameKey
        If Not String.IsNullOrEmpty(CustomName) Then o("name") = CustomName
        If Not String.IsNullOrEmpty(Shortcut) Then o("shortcut") = Shortcut
        o("visible") = Visible
        If Not String.IsNullOrEmpty(SortFieldId) Then o("sortFieldId") = SortFieldId
        o("sortDescending") = SortDescending
        Dim cols As New JsonArray()
        For Each c In Columns
            cols.Add(c.ToJson())
        Next
        o("columns") = cols
        Dim wObj As New JsonObject()
        For Each pair In Widths.OrderBy(Function(p) p.Key, StringComparer.OrdinalIgnoreCase)
            If Not Double.IsNaN(pair.Value) AndAlso Not Double.IsInfinity(pair.Value) AndAlso pair.Value >= 8 AndAlso pair.Value <= 4000 Then
                wObj(pair.Key) = Math.Round(pair.Value, 1)
            End If
        Next
        o("widths") = wObj
        Return o
    End Function

    Public Shared Function FromJson(node As JsonNode) As ColumnViewDef
        Dim o = TryCast(node, JsonObject)
        If o Is Nothing Then Return Nothing
        Dim id = PanelTab.JsonText(o, "id")
        If String.IsNullOrWhiteSpace(id) Then Return Nothing
        Dim v As New ColumnViewDef() With {
            .Id = id.Trim(),
            .Slot = CInt(Math.Max(0, PanelTab.JsonNumber(o, "slot", 0))),
            .NameKey = If(PanelTab.JsonText(o, "nameKey"), ""),
            .CustomName = If(PanelTab.JsonText(o, "name"), ""),
            .Shortcut = If(PanelTab.JsonText(o, "shortcut"), ""),
            .Visible = PanelTab.JsonFlag(o, "visible"),
            .SortFieldId = If(PanelTab.JsonText(o, "sortFieldId"), StandardColumnProvider.NameField),
            .SortDescending = PanelTab.JsonFlag(o, "sortDescending")
        }
        Dim colsNode As JsonNode = Nothing
        Dim colsArr = If(o.TryGetPropertyValue("columns", colsNode), TryCast(colsNode, JsonArray), Nothing)
        If colsArr IsNot Nothing Then
            For Each cn In colsArr
                Dim spec = ColumnSpec.FromJson(cn)
                If spec IsNot Nothing Then v.Columns.Add(spec)
            Next
        End If
        Dim widthsNode As JsonNode = Nothing
        Dim widthsObj = If(o.TryGetPropertyValue("widths", widthsNode), TryCast(widthsNode, JsonObject), Nothing)
        If widthsObj IsNot Nothing Then
            For Each pair In widthsObj
                Dim w = PanelTab.JsonNumber(widthsObj, pair.Key, Double.NaN)
                If Not Double.IsNaN(w) AndAlso w >= 8 AndAlso w <= 4000 Then v.Widths(pair.Key) = w
            Next
        End If
        Return v
    End Function
End Class

' All 14 named owner column views and their per-view persistence in Commander's settings store.
Public NotInheritable Class ColumnViewStore
    Public Const SettingKey As String = "columns.views"

    Private ReadOnly _views As New List(Of ColumnViewDef)()

    Public ReadOnly Property Views As IReadOnlyList(Of ColumnViewDef)
        Get
            Return _views
        End Get
    End Property

    Public Sub New(Optional views As IEnumerable(Of ColumnViewDef) = Nothing)
        If views IsNot Nothing Then
            For Each v In views
                If v IsNot Nothing Then _views.Add(v.Clone())
            Next
        Else
            _views.AddRange(DefaultViews())
        End If
    End Sub

    Private Shared Function Std(fieldId As String, headerKey As String, Optional align As ColumnAlign = ColumnAlign.Left) As ColumnSpec
        Return New ColumnSpec(fieldId, headerKey, align, Double.NaN)
    End Function

    Private Shared Function Col(fieldId As String, headerKey As String, align As ColumnAlign, widthDips As Double) As ColumnSpec
        Return New ColumnSpec(fieldId, headerKey, align, widthDips)
    End Function

    Private Shared Function BuiltIn(id As String, slot As Integer, nameKey As String, shortcut As String,
                                    visible As Boolean, ParamArray cols As ColumnSpec()) As ColumnViewDef
        Return New ColumnViewDef() With {
            .Id = id,
            .Slot = slot,
            .NameKey = nameKey,
            .Shortcut = shortcut,
            .Visible = visible,
            .IsBuiltIn = True,
            .Columns = cols.ToList(),
            .SortFieldId = StandardColumnProvider.NameField,
            .SortDescending = False
        }
    End Function

    ' All 14 named owner column views in exact order 1..14.
    ' Per the 2026-12-17 quiz, folder sizes+dates (slot 1) and photo date-taken+size (slot 2) are visible first.
    Public Shared Function DefaultViews() As List(Of ColumnViewDef)
        Return New List(Of ColumnViewDef) From {
            BuiltIn("folder-sizes", 1, "colview.folderSizes", "Ctrl+1", True,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("filedo.folderSize", "col.folderSize", ColumnAlign.Right, 110),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right),
                    Std(StandardColumnProvider.ModifiedField, "col.date"),
                    Col("filedo.created", "col.created", ColumnAlign.Left, 130)),
            BuiltIn("photo-date-size", 2, "colview.photoDateSize", "Ctrl+2", True,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("fact.dateTaken", "col.dateTaken", ColumnAlign.Left, 130),
                    Col("addon.image.dimensions", "col.dimensions", ColumnAlign.Right, 100),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right),
                    Std(StandardColumnProvider.ModifiedField, "col.date")),
            BuiltIn("music-tags", 3, "colview.musicTags", "Ctrl+3", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("fact.artist", "col.artist", ColumnAlign.Left, 120),
                    Col("fact.title", "col.title", ColumnAlign.Left, 140),
                    Col("fact.album", "col.album", ColumnAlign.Left, 120),
                    Col("fact.year", "col.year", ColumnAlign.Right, 55),
                    Col("fact.track", "col.track", ColumnAlign.Right, 45),
                    Col("fact.genre", "col.genre", ColumnAlign.Left, 90)),
            BuiltIn("video-info", 4, "colview.videoInfo", "Ctrl+4", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("addon.video.resolution", "col.resolution", ColumnAlign.Right, 100),
                    Col("addon.video.duration", "col.duration", ColumnAlign.Right, 80),
                    Col("addon.video.fps", "col.fps", ColumnAlign.Right, 60),
                    Col("addon.video.codec", "col.codec", ColumnAlign.Left, 90),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right)),
            BuiltIn("photo-exif", 5, "colview.photoExif", "Ctrl+5", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("fact.dateTaken", "col.dateTaken", ColumnAlign.Left, 130),
                    Col("addon.image.dimensions", "col.dimensions", ColumnAlign.Right, 100),
                    Col("addon.image.bitDepth", "col.bitDepth", ColumnAlign.Right, 70),
                    Col("addon.image.camera", "col.camera", ColumnAlign.Left, 120),
                    Col("addon.image.iso", "col.iso", ColumnAlign.Right, 60),
                    Col("addon.image.exposure", "col.exposure", ColumnAlign.Right, 80)),
            BuiltIn("pdf-info", 6, "colview.pdfInfo", "Ctrl+6", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("addon.doc.pages", "col.pages", ColumnAlign.Right, 65),
                    Col("addon.doc.title", "col.title", ColumnAlign.Left, 150),
                    Col("addon.doc.author", "col.author", ColumnAlign.Left, 120),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right)),
            BuiltIn("text-encoding", 7, "colview.textEncoding", "Ctrl+7", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("filedo.encoding", "col.encoding", ColumnAlign.Left, 110),
                    Col("filedo.lineEnding", "col.lineEnding", ColumnAlign.Left, 75),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right),
                    Std(StandardColumnProvider.ModifiedField, "col.date")),
            BuiltIn("ebooks", 8, "colview.ebooks", "Ctrl+8", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("addon.doc.author", "col.author", ColumnAlign.Left, 130),
                    Col("addon.doc.title", "col.title", ColumnAlign.Left, 160),
                    Col("addon.doc.pages", "col.pages", ColumnAlign.Right, 65),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right)),
            BuiltIn("crc-version", 9, "colview.crcVersion", "Ctrl+9", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("filedo.crc32", "col.crc32", ColumnAlign.Left, 90),
                    Col("filedo.sha256", "col.sha256", ColumnAlign.Left, 140),
                    Col("filedo.fileVersion", "col.fileVersion", ColumnAlign.Left, 100),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right)),
            BuiltIn("hard-links", 10, "colview.hardLinks", "Ctrl+0", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("filedo.hardLinks", "col.hardLinks", ColumnAlign.Right, 80),
                    Col("filedo.linkTarget", "col.linkTarget", ColumnAlign.Left, 180),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right),
                    Std(StandardColumnProvider.ModifiedField, "col.date")),
            BuiltIn("dates", 11, "colview.dates", "Ctrl+Shift+1", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Std(StandardColumnProvider.ModifiedField, "col.date"),
                    Col("filedo.created", "col.created", ColumnAlign.Left, 130),
                    Col("filedo.accessed", "col.accessed", ColumnAlign.Left, 130),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right)),
            BuiltIn("links", 12, "colview.links", "Ctrl+Shift+2", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("filedo.linkType", "col.linkType", ColumnAlign.Left, 90),
                    Col("filedo.linkTarget", "col.linkTarget", ColumnAlign.Left, 200),
                    Std(StandardColumnProvider.ModifiedField, "col.date")),
            BuiltIn("shortcut-targets", 13, "colview.shortcutTargets", "Ctrl+Shift+3", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Col("filedo.shortcutTarget", "col.shortcutTarget", ColumnAlign.Left, 200),
                    Col("filedo.shortcutArgs", "col.shortcutArgs", ColumnAlign.Left, 120),
                    Std(StandardColumnProvider.ModifiedField, "col.date")),
            BuiltIn("comments", 14, "colview.comments", "Ctrl+Shift+4", False,
                    Std(StandardColumnProvider.NameField, "col.name"),
                    Std(StandardColumnProvider.ExtField, "col.ext"),
                    Std(StandardColumnProvider.SizeField, "col.size", ColumnAlign.Right),
                    Std(StandardColumnProvider.ModifiedField, "col.date"),
                    Col("filedo.comment", "col.comment", ColumnAlign.Left, 240))
        }
    End Function

    Public Shared Function Load(file As SettingsStore.SettingsFile) As ColumnViewStore
        Dim store As New ColumnViewStore()
        If file Is Nothing Then Return store
        Dim arr = TryCast(file.GetNode(SettingKey), JsonArray)
        If arr Is Nothing Then Return store
        For Each node In arr
            Dim saved = ColumnViewDef.FromJson(node)
            If saved Is Nothing Then Continue For
            Dim existing = store.FindById(saved.Id)
            If existing IsNot Nothing Then
                existing.Visible = saved.Visible
                If Not String.IsNullOrEmpty(saved.CustomName) Then existing.CustomName = saved.CustomName
                If Not String.IsNullOrEmpty(saved.SortFieldId) Then existing.SortFieldId = saved.SortFieldId
                existing.SortDescending = saved.SortDescending
                existing.Widths.Clear()
                For Each pair In saved.Widths
                    existing.Widths(pair.Key) = pair.Value
                Next
                If saved.Columns.Count > 0 Then
                    existing.Columns = saved.Columns.Select(Function(c) c.Clone()).ToList()
                End If
            Else
                saved.IsBuiltIn = False
                If saved.Columns.Count > 0 Then store._views.Add(saved)
            End If
        Next
        Return store
    End Function

    Public Sub Save(file As SettingsStore.SettingsFile)
        If file Is Nothing Then Return
        Dim arr As New JsonArray()
        For Each v In _views
            arr.Add(v.ToJson())
        Next
        file.SetNode(SettingKey, arr)
    End Sub

    Public Function FindById(id As String) As ColumnViewDef
        If String.IsNullOrWhiteSpace(id) Then Return Nothing
        Return _views.FirstOrDefault(Function(v) String.Equals(v.Id, id, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Function FindBySlot(slot As Integer) As ColumnViewDef
        If slot <= 0 Then Return Nothing
        Return _views.FirstOrDefault(Function(v) v.Slot = slot)
    End Function

    Public Function FindByShortcut(chordText As String) As ColumnViewDef
        Dim canonical = KeyChord.Canonical(chordText)
        If String.IsNullOrEmpty(canonical) Then Return Nothing
        Return _views.FirstOrDefault(Function(v) String.Equals(KeyChord.Canonical(v.Shortcut), canonical, StringComparison.OrdinalIgnoreCase))
    End Function

    Public Function VisibleViews() As List(Of ColumnViewDef)
        Return _views.Where(Function(v) v.Visible).ToList()
    End Function

    Public Function HiddenViews() As List(Of ColumnViewDef)
        Return _views.Where(Function(v) Not v.Visible).ToList()
    End Function

    Public Sub SetVisible(id As String, visible As Boolean)
        Dim v = FindById(id)
        If v IsNot Nothing Then v.Visible = visible
    End Sub

    Public Sub UpdateViewPreferences(id As String, widths As IDictionary(Of String, Double),
                                     sortFieldId As String, sortDescending As Boolean)
        Dim v = FindById(id)
        If v Is Nothing Then Return
        If widths IsNot Nothing AndAlso Not Object.ReferenceEquals(v.Widths, widths) Then
            Dim snapshot = widths.ToList()
            v.Widths.Clear()
            For Each pair In snapshot
                If Not Double.IsNaN(pair.Value) AndAlso Not Double.IsInfinity(pair.Value) AndAlso pair.Value >= 8 AndAlso pair.Value <= 4000 Then
                    v.Widths(pair.Key) = pair.Value
                End If
            Next
        ElseIf widths Is Nothing Then
            v.Widths.Clear()
        End If
        v.SortFieldId = If(String.IsNullOrEmpty(sortFieldId), StandardColumnProvider.NameField, sortFieldId)
        v.SortDescending = sortDescending
    End Sub

    Public Sub ResetView(id As String)
        Dim defaults = DefaultViews().FirstOrDefault(Function(d) String.Equals(d.Id, id, StringComparison.OrdinalIgnoreCase))
        Dim existing = FindById(id)
        If defaults Is Nothing OrElse existing Is Nothing Then Return
        existing.CustomName = defaults.CustomName
        existing.Visible = defaults.Visible
        existing.Shortcut = defaults.Shortcut
        existing.SortFieldId = defaults.SortFieldId
        existing.SortDescending = defaults.SortDescending
        existing.Widths.Clear()
        existing.Columns = defaults.Columns.Select(Function(c) c.Clone()).ToList()
    End Sub
End Class
