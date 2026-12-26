Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

Friend NotInheritable Class FolderTreeNode
    Public Property FullPath As String = ""
    Public Property Label As String = ""
    Public Property IsBucket As Boolean
    Public Property IsLoaded As Boolean
    Public ReadOnly Property Children As New List(Of FolderTreeNode)()

    Public Overrides Function ToString() As String
        Return Label
    End Function
End Class

' Shared folder-tree model for Alt+F10 / Ctrl+F8 navigation and M6 bucket drop targets (FILEDO-0699).
Friend NotInheritable Class FolderTreeModel
    Private Sub New()
    End Sub

    Public Shared Function BuildRoots(Optional bucketFolders As IEnumerable(Of String) = Nothing,
                                      Optional driveRoots As IEnumerable(Of String) = Nothing) As List(Of FolderTreeNode)
        Dim roots As New List(Of FolderTreeNode)()
        Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)

        If bucketFolders IsNot Nothing Then
            For Each raw In bucketFolders
                Dim normalized = NormalizePath(raw)
                If String.IsNullOrEmpty(normalized) OrElse Not seen.Add("bucket:" & normalized) Then Continue For
                Dim name = Path.GetFileName(normalized)
                If String.IsNullOrEmpty(name) Then name = normalized
                roots.Add(New FolderTreeNode With {
                    .FullPath = normalized,
                    .Label = name,
                    .IsBucket = True
                })
            Next
        End If

        Dim drives = If(driveRoots IsNot Nothing, driveRoots, DefaultDriveRoots())
        For Each raw In drives
            Dim normalized = NormalizePath(raw)
            If String.IsNullOrEmpty(normalized) OrElse Not seen.Add("drive:" & normalized) Then Continue For
            roots.Add(New FolderTreeNode With {
                .FullPath = normalized,
                .Label = normalized,
                .IsBucket = False
            })
        Next

        Return roots
    End Function

    Public Shared Function LoadChildren(node As FolderTreeNode) As IReadOnlyList(Of FolderTreeNode)
        If node Is Nothing Then Return Array.Empty(Of FolderTreeNode)()
        If node.IsLoaded Then Return node.Children
        node.Children.Clear()
        node.IsLoaded = True
        If String.IsNullOrEmpty(node.FullPath) OrElse Not Directory.Exists(node.FullPath) Then Return node.Children
        Try
            Dim dirs = Directory.GetDirectories(node.FullPath)
            Array.Sort(dirs, StringComparer.OrdinalIgnoreCase)
            For Each dirPath In dirs
                Dim normalized = NormalizePath(dirPath)
                Dim label = Path.GetFileName(normalized)
                If String.IsNullOrEmpty(label) Then label = normalized
                node.Children.Add(New FolderTreeNode With {
                    .FullPath = normalized,
                    .Label = label,
                    .IsBucket = node.IsBucket
                })
            Next
        Catch
        End Try
        Return node.Children
    End Function

    Public Shared Function CanDropTo(sources As IEnumerable(Of String), target As String) As Boolean
        If sources Is Nothing OrElse String.IsNullOrWhiteSpace(target) Then Return False
        Dim normalizedTarget = NormalizePath(target)
        If String.IsNullOrEmpty(normalizedTarget) OrElse Not Directory.Exists(normalizedTarget) Then Return False

        Dim list = sources.Where(Function(s) Not String.IsNullOrWhiteSpace(s)).ToList()
        If list.Count = 0 Then Return False

        If list.Any(Function(s) CommanderWindow.IsSameOrInside(s, normalizedTarget)) Then Return False
        If list.All(Function(s) CommanderWindow.SamePath(Path.GetDirectoryName(s), normalizedTarget)) Then Return False
        Return True
    End Function

    Private Shared Function DefaultDriveRoots() As IEnumerable(Of String)
        Try
            Return DriveInfo.GetDrives().
                Where(Function(d) d.IsReady).
                Select(Function(d) d.RootDirectory.FullName).
                ToList()
        Catch
            Return Array.Empty(Of String)()
        End Try
    End Function

    Private Shared Function NormalizePath(raw As String) As String
        If String.IsNullOrWhiteSpace(raw) Then Return ""
        Try
            Dim full = Path.GetFullPath(raw.Trim())
            If full.Length > 3 Then
                full = Path.TrimEndingDirectorySeparator(full)
            End If
            Return full
        Catch
            Return ""
        End Try
    End Function
End Class
