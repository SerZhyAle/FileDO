Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Linq

' One row of a Commander panel (FILEDO-0400): a file, a folder, or the ".." row that leads up.
' Plain data with no WPF types, so the folder reader builds it off the screen thread.
Public NotInheritable Class PanelItem
    Public ReadOnly Property Name As String
    Public ReadOnly Property Ext As String
    Public ReadOnly Property Size As Long
    Public ReadOnly Property Modified As DateTime
    Public ReadOnly Property IsFolder As Boolean
    Public ReadOnly Property IsParent As Boolean
    Public ReadOnly Property Attributes As FileAttributes

    ' Marked for a group action. Only files and folders can be marked, never "..".
    Public Property Marked As Boolean

    ' FILEDO-0711: optional absolute path and missing marker for working list virtual items.
    Public Property FullPath As String
    Public Property IsMissing As Boolean
    ' FILEDO-1901: optional display label, sort grouping, drive icon kind, and stable resource id for remote drives.
    Public Property DisplayName As String
    Public Property SortGroup As Integer
    Public Property SortKey As String
    Public Property RemoteDriveType As DriveType?
    Public Property RemoteResourceId As String

    Public ReadOnly Property IsRemoteDrive As Boolean
        Get
            Return RemoteDriveType.HasValue
        End Get
    End Property

    Public ReadOnly Property DisplayLabel As String
        Get
            Return If(Not String.IsNullOrEmpty(DisplayName), DisplayName, Name)
        End Get
    End Property

    ' Unique row identity within a panel (FullPath for working list rows, RemoteResourceId for remote drives, Name for normal folders).
    Public ReadOnly Property IdentityKey As String
        Get
            If Not String.IsNullOrEmpty(FullPath) Then Return FullPath
            If Not String.IsNullOrEmpty(RemoteResourceId) Then Return RemoteResourceId
            Return Name
        End Get
    End Property

    ' Real parent folder of a working list item, or empty string when not set / root.
    Public ReadOnly Property ParentFolder As String
        Get
            Return If(WorkingList.ParentFolderOf(FullPath), "")
        End Get
    End Property

    Public Sub New(name As String, size As Long, modified As DateTime, isFolder As Boolean,
                   Optional attributes As FileAttributes = FileAttributes.Normal)
        Me.Name = name
        Me.Size = size
        Me.Modified = modified
        Me.IsFolder = isFolder
        Me.Attributes = attributes
        Ext = If(isFolder, "", ExtensionOf(name))
    End Sub

    Private Sub New()
        Name = ".."
        Ext = ""
        IsFolder = True
        IsParent = True
    End Sub

    Public Shared Function Parent() As PanelItem
        Return New PanelItem()
    End Function

    ' The part after the last dot in the file name segment (".gitignore" and "v1.0\README" have no extension).
    Public Shared Function ExtensionOf(name As String) As String
        If String.IsNullOrEmpty(name) Then Return ""
        Dim lastSep = name.LastIndexOfAny({"\"c, "/"c})
        Dim dot = name.LastIndexOf("."c)
        If dot <= lastSep + 1 OrElse dot = name.Length - 1 Then Return ""
        Return name.Substring(dot + 1)
    End Function

    ' The name without its extension, as the Name column shows it beside a separate Ext column.
    Public ReadOnly Property BaseName As String
        Get
            If IsFolder OrElse Ext.Length = 0 Then Return DisplayLabel
            Return Name.Substring(0, Name.Length - Ext.Length - 1)
        End Get
    End Property

    Public Function SizeText(culture As CultureInfo) As String
        If IsParent Then Return ""
        If IsMissing Then Return CommanderText.T("wl.missing")
        If IsFolder Then Return "<DIR>"
        Return Size.ToString("N0", culture)
    End Function

    Public Function DateText(culture As CultureInfo) As String
        If IsParent OrElse Modified = DateTime.MinValue Then Return ""
        Return Modified.ToString("g", culture)
    End Function
End Class

Public Enum PanelColumn
    Name = 0
    Ext = 1
    Size = 2
    Modified = 3
End Enum

' The panel's order: ".." always first, then folders, then files; inside each group by the chosen
' column, ties broken by name so the order is stable. Folders keep the name order when sorting by
' Ext or Size (they have neither), as two-panel file managers do.
Public NotInheritable Class PanelSort
    Implements IComparer(Of PanelItem)

    Public Const ParallelSortThreshold As Integer = 4096

    Public ReadOnly Property Column As PanelColumn
    Public ReadOnly Property Descending As Boolean

    Public Sub New(column As PanelColumn, descending As Boolean)
        Me.Column = column
        Me.Descending = descending
    End Sub

    Public Function SameOrder(other As PanelSort) As Boolean
        Return other IsNot Nothing AndAlso Column = other.Column AndAlso Descending = other.Descending
    End Function

    Public Shared Function SortList(items As List(Of PanelItem), comparer As IComparer(Of PanelItem)) As List(Of PanelItem)
        If items Is Nothing Then Return New List(Of PanelItem)()
        If items.Count < 2 OrElse comparer Is Nothing Then Return items
        If items.Count >= ParallelSortThreshold Then
            Return items.AsParallel().OrderBy(Function(x) x, comparer).ToList()
        End If
        items.Sort(comparer)
        Return items
    End Function

    Public Function Compare(a As PanelItem, b As PanelItem) As Integer Implements IComparer(Of PanelItem).Compare
        If ReferenceEquals(a, b) Then Return 0
        If a.IsParent Then Return -1
        If b.IsParent Then Return 1
        If a.IsFolder <> b.IsFolder Then Return If(a.IsFolder, -1, 1)
        If a.SortGroup <> b.SortGroup Then Return a.SortGroup.CompareTo(b.SortGroup)
        If Not String.IsNullOrEmpty(a.SortKey) OrElse Not String.IsNullOrEmpty(b.SortKey) Then
            Dim keyCmp = StringComparer.OrdinalIgnoreCase.Compare(If(a.SortKey, ""), If(b.SortKey, ""))
            If keyCmp <> 0 Then Return If(Descending AndAlso Column = PanelColumn.Name, -keyCmp, keyCmp)
        End If
        Dim result = 0
        Select Case Column
            Case PanelColumn.Ext
                If Not a.IsFolder Then result = StrCmpLogicalW(a.Ext, b.Ext)
            Case PanelColumn.Size
                If Not a.IsFolder Then result = a.Size.CompareTo(b.Size)
            Case PanelColumn.Modified
                result = a.Modified.CompareTo(b.Modified)
        End Select
        If result = 0 Then result = StrCmpLogicalW(a.DisplayLabel, b.DisplayLabel)
        If result = 0 Then result = String.CompareOrdinal(a.DisplayLabel, b.DisplayLabel)
        If result = 0 Then result = String.CompareOrdinal(If(a.RemoteResourceId, ""), If(b.RemoteResourceId, ""))
        If result = 0 Then result = String.CompareOrdinal(a.Name, b.Name)
        Dim folderByName = a.IsFolder AndAlso (Column = PanelColumn.Ext OrElse Column = PanelColumn.Size)
        Return If(Descending AndAlso Not folderByName, -result, result)
    End Function

    <System.Runtime.InteropServices.DllImport("shlwapi.dll", CharSet:=System.Runtime.InteropServices.CharSet.Unicode)>
    Private Shared Function StrCmpLogicalW(psz1 As String, psz2 As String) As Integer
    End Function
End Class
