Option Strict On
Option Explicit On
Option Infer On

Imports FileDOCommander.FileDOCommander
Imports System.Globalization
Imports System.Threading

' Async batch column provider adapting M6's read-only FactReader (FILEDO-0700) without duplicating parsing (FILEDO-1531).
Public NotInheritable Class FactReaderColumnProvider
    Implements IBatchColumnProvider

    Public Const Id As String = "fact"

    Private Shared ReadOnly _fields As ColumnFieldDef() = {
        New ColumnFieldDef(Id, "dateTaken", "col.dateTaken", "Date taken", ColumnValueKind.DateTime, ColumnAlign.Left, 130, True),
        New ColumnFieldDef(Id, "artist", "col.artist", "Artist", ColumnValueKind.Text, ColumnAlign.Left, 120, True),
        New ColumnFieldDef(Id, "title", "col.title", "Title", ColumnValueKind.Text, ColumnAlign.Left, 140, True),
        New ColumnFieldDef(Id, "album", "col.album", "Album", ColumnValueKind.Text, ColumnAlign.Left, 120, True),
        New ColumnFieldDef(Id, "year", "col.year", "Year", ColumnValueKind.Number, ColumnAlign.Right, 55, True),
        New ColumnFieldDef(Id, "track", "col.track", "Track", ColumnValueKind.Number, ColumnAlign.Right, 45, True),
        New ColumnFieldDef(Id, "genre", "col.genre", "Genre", ColumnValueKind.Text, ColumnAlign.Left, 90, True)
    }

    Public ReadOnly Property ProviderId As String Implements IColumnProvider.ProviderId
        Get
            Return Id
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
        If item Is Nothing OrElse String.IsNullOrWhiteSpace(fieldName) Then Return ColumnValue.EmptyValue()
        Dim batch = ReadBatch(folder, {item}, {fieldName}, culture, options, ct)
        Dim perField As Dictionary(Of String, ColumnValue) = Nothing
        If batch.TryGetValue(item.IdentityKey, perField) AndAlso perField IsNot Nothing Then
            Dim val As ColumnValue = Nothing
            If perField.TryGetValue(fieldName, val) Then Return val
        End If
        Return ColumnValue.EmptyValue()
    End Function

    Public Function ReadBatch(folder As String, items As IReadOnlyList(Of PanelItem),
                              fieldNames As IReadOnlyList(Of String), culture As CultureInfo,
                              options As LookOptions,
                              ct As CancellationToken) As IReadOnlyDictionary(Of String, Dictionary(Of String, ColumnValue)) Implements IBatchColumnProvider.ReadBatch
        Dim results As New Dictionary(Of String, Dictionary(Of String, ColumnValue))(StringComparer.OrdinalIgnoreCase)
        If items Is Nothing OrElse items.Count = 0 OrElse fieldNames Is Nothing OrElse fieldNames.Count = 0 Then
            Return results
        End If

        Dim activeCulture = If(culture, CultureInfo.InvariantCulture)
        Dim opts = If(options, New LookOptions())
        Dim dateCulture = LookOptions.DateCulture(activeCulture, opts.ShortYear)

        For Each item In items
            ct.ThrowIfCancellationRequested()
            If item Is Nothing Then Continue For
            Dim row As New Dictionary(Of String, ColumnValue)(StringComparer.OrdinalIgnoreCase)
            results(item.IdentityKey) = row

            If item.IsParent OrElse item.IsFolder Then
                FillAll(row, fieldNames, ColumnValue.EmptyValue())
                Continue For
            End If
            If item.IsMissing Then
                FillAll(row, fieldNames, ColumnValue.InaccessibleValue())
                Continue For
            End If

            Dim fullPath = FactPathHelper.ResolveItemPath(folder, item)
            If String.IsNullOrEmpty(fullPath) Then
                FillAll(row, fieldNames, ColumnValue.UnsupportedValue())
                Continue For
            End If

            Dim fact = FactReader.ReadSingle(fullPath)
            Select Case fact.Outcome
                Case FactOutcome.Inaccessible
                    FillAll(row, fieldNames, ColumnValue.InaccessibleValue())
                Case FactOutcome.Unsupported
                    FillAll(row, fieldNames, ColumnValue.UnsupportedValue())
                Case FactOutcome.Malformed
                    FillAll(row, fieldNames, ColumnValue.EmptyValue())
                Case FactOutcome.Supported
                    For Each f In fieldNames
                        If String.IsNullOrEmpty(f) Then Continue For
                        Select Case f.ToLowerInvariant()
                            Case "datetaken"
                                If fact.DateTaken.HasValue Then
                                    row(f) = ColumnValue.FromDate(fact.DateTaken.Value, fact.DateTaken.Value.ToString("g", dateCulture))
                                Else
                                    row(f) = ColumnValue.EmptyValue()
                                End If
                            Case "artist"
                                row(f) = ColumnValue.FromText(fact.Music?.Artist)
                            Case "title"
                                row(f) = ColumnValue.FromText(fact.Music?.Title)
                            Case "album"
                                row(f) = ColumnValue.FromText(fact.Music?.Album)
                            Case "year"
                                If fact.Music IsNot Nothing AndAlso fact.Music.Year.HasValue Then
                                    row(f) = ColumnValue.FromNumber(fact.Music.Year.Value, fact.Music.Year.Value.ToString(CultureInfo.InvariantCulture))
                                Else
                                    row(f) = ColumnValue.EmptyValue()
                                End If
                            Case "track"
                                If fact.Music IsNot Nothing AndAlso fact.Music.TrackNumber.HasValue Then
                                    row(f) = ColumnValue.FromNumber(fact.Music.TrackNumber.Value, fact.Music.TrackNumber.Value.ToString(CultureInfo.InvariantCulture))
                                Else
                                    row(f) = ColumnValue.EmptyValue()
                                End If
                            Case "genre"
                                row(f) = ColumnValue.FromText(fact.Music?.Genre)
                            Case Else
                                row(f) = ColumnValue.UnsupportedValue()
                        End Select
                    Next
                Case Else
                    FillAll(row, fieldNames, ColumnValue.EmptyValue())
            End Select
        Next
        Return results
    End Function

    Private Shared Sub FillAll(row As Dictionary(Of String, ColumnValue), fieldNames As IReadOnlyList(Of String), val As ColumnValue)
        For Each f In fieldNames
            If Not String.IsNullOrEmpty(f) Then row(f) = val
        Next
    End Sub

End Class
