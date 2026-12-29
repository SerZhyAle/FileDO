Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Threading

' View rules, operations interface, and default adapter for the "What is open to my devices"
' window (FILEDO-1657, REMOTE-CONTROL 0.29 rule 33, WINDOW.md 0.29 sections 3, 4b, and 6).
' Holds no state and no path rule of its own: every read and edit goes through ExchangeOffered
' (FILEDO-1656). Opening the screen changes nothing; every action takes effect immediately.
Friend Interface IOfferedFoldersOperations
    Inherits IDisposable

    Event Changed As EventHandler

    ReadOnly Property Producer As OfferedProducer
    Function CurrentEntryId() As String
    Function IsPersonalActive() As Boolean
    Function IsShareManagerInstalled() As Boolean
    Function Snapshot(lang As String) As OfferedSnapshot
    Function AddDriveAsync(driveRoot As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function AddFolderAsync(folderPath As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function RenameAsync(idOrPath As String, newName As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function SetReadOnlyAsync(idOrPath As String, isReadOnly As Boolean, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function RemoveAsync(idOrPath As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function AddAllDrivesAsync(lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function ShowAllDrivesAgainAsync(lang As String, ct As CancellationToken) As Task(Of OfferedEditResult)
    Function PickFolderToAdd(owner As Window, lang As String) As String
    Function PromptRename(owner As Window, currentName As String, lang As String, role As Func(Of String, Brush)) As String
    Sub HandOverToShareManager()
End Interface

Friend NotInheritable Class DefaultOfferedFoldersOperations
    Implements IOfferedFoldersOperations

    Private ReadOnly _owner As CommanderWindow
    Private _disposed As Boolean

    Public Event Changed As EventHandler Implements IOfferedFoldersOperations.Changed

    Public Sub New(owner As CommanderWindow)
        If owner Is Nothing Then Throw New ArgumentNullException(NameOf(owner))
        _owner = owner
        AddHandler ExchangeOffered.Changed, AddressOf OnAnyChanged
        AddHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleStateChanged
        AddHandler ExchangeCircle.AccessModeChanged, AddressOf OnAccessModeChanged
        AddHandler CommanderExchange.Changed, AddressOf OnAnyChanged
    End Sub

    Private Sub OnAnyChanged(sender As Object, e As EventArgs)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Private Sub OnCircleStateChanged(sender As Object, status As ExchangeCircleStatusInfo)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Private Sub OnAccessModeChanged(sender As Object, mode As ExchangeKitAccessMode)
        RaiseEvent Changed(Me, EventArgs.Empty)
    End Sub

    Public ReadOnly Property Producer As OfferedProducer Implements IOfferedFoldersOperations.Producer
        Get
            Return If(IsShareManagerInstalled(), OfferedProducer.ShareManager, ExchangeOffered.Producer)
        End Get
    End Property

    Public Function CurrentEntryId() As String Implements IOfferedFoldersOperations.CurrentEntryId
        If CommanderWindow.CurrentState() <> ExchangeState.SignedIn Then Return ""
        Dim e = CommanderExchange.Entry()
        Return If(e Is Nothing OrElse String.IsNullOrEmpty(e.EntryId), "", e.EntryId.Trim())
    End Function

    Public Function IsPersonalActive() As Boolean Implements IOfferedFoldersOperations.IsPersonalActive
        Return CommanderWindow.CurrentState() = ExchangeState.SignedIn AndAlso ExchangeCommands.IsPersonalNow()
    End Function

    Public Function IsShareManagerInstalled() As Boolean Implements IOfferedFoldersOperations.IsShareManagerInstalled
        Return _owner.IsShareManagerPresentForOffered()
    End Function

    Public Function Snapshot(lang As String) As OfferedSnapshot Implements IOfferedFoldersOperations.Snapshot
        Return ExchangeOffered.Snapshot(lang)
    End Function

    Public Function AddDriveAsync(driveRoot As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.AddDriveAsync
        Return ExchangeOffered.AddDriveAsync(driveRoot, lang, ct)
    End Function

    Public Function AddFolderAsync(folderPath As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.AddFolderAsync
        Return ExchangeOffered.AddFolderAsync(folderPath, lang, ct)
    End Function

    Public Function RenameAsync(idOrPath As String, newName As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.RenameAsync
        Return ExchangeOffered.RenameAsync(idOrPath, newName, lang, ct)
    End Function

    Public Function SetReadOnlyAsync(idOrPath As String, isReadOnly As Boolean, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.SetReadOnlyAsync
        Return ExchangeOffered.SetReadOnlyAsync(idOrPath, isReadOnly, lang, ct)
    End Function

    Public Function RemoveAsync(idOrPath As String, lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.RemoveAsync
        Return ExchangeOffered.RemoveAsync(idOrPath, lang, ct)
    End Function

    Public Function AddAllDrivesAsync(lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.AddAllDrivesAsync
        Return ExchangeOffered.AddAllDrivesAsync(lang, ct)
    End Function

    Public Function ShowAllDrivesAgainAsync(lang As String, ct As CancellationToken) As Task(Of OfferedEditResult) Implements IOfferedFoldersOperations.ShowAllDrivesAgainAsync
        Return ExchangeOffered.ShowAllDrivesAgainAsync(lang, ct)
    End Function

    Public Function PickFolderToAdd(owner As Window, lang As String) As String Implements IOfferedFoldersOperations.PickFolderToAdd
        Dim dialog As New Microsoft.Win32.OpenFolderDialog() With {
            .Title = ExchangeTexts.T("exch.offered.pickFolder.title", lang),
            .Multiselect = False
        }
        If dialog.ShowDialog(owner).GetValueOrDefault() AndAlso Not String.IsNullOrWhiteSpace(dialog.FolderName) Then
            Return dialog.FolderName
        End If
        Return ""
    End Function

    Public Function PromptRename(owner As Window, currentName As String, lang As String, role As Func(Of String, Brush)) As String Implements IOfferedFoldersOperations.PromptRename
        Return OfferedRenameDialog.Ask(owner, currentName, lang, role)
    End Function

    Public Sub HandOverToShareManager() Implements IOfferedFoldersOperations.HandOverToShareManager
        _owner.HandOverToShareManager()
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        If _disposed Then Return
        _disposed = True
        RemoveHandler ExchangeOffered.Changed, AddressOf OnAnyChanged
        RemoveHandler ExchangeCircle.CircleStateChanged, AddressOf OnCircleStateChanged
        RemoveHandler ExchangeCircle.AccessModeChanged, AddressOf OnAccessModeChanged
        RemoveHandler CommanderExchange.Changed, AddressOf OnAnyChanged
    End Sub
End Class

Public Module OfferedFoldersModel

    Public Const ShareManagerPageName As String = "offered-folders"

    Public Function BuildShareManagerShowArgs() As List(Of String)
        Return New List(Of String) From {"show", "--page", ShareManagerPageName}
    End Function

    ' An immediate non-zero exit means the installed Share Manager does not support --page offered-folders.
    Public Function ShouldFallBackToMainWindow(exitCode As Integer?) As Boolean
        Return exitCode.HasValue AndAlso exitCode.Value <> 0
    End Function

    Public Function RowAutomationId(index As Integer) As String
        Return "offered-entry." & index.ToString(CultureInfo.InvariantCulture)
    End Function

    Public Function RowReadOnlyId(index As Integer) As String
        Return RowAutomationId(index) & ".read-only"
    End Function

    Public Function RowRenameId(index As Integer) As String
        Return RowAutomationId(index) & ".rename"
    End Function

    Public Function RowRemoveId(index As Integer) As String
        Return RowAutomationId(index) & ".remove"
    End Function

    Public Function PendingOfferId(index As Integer) As String
        If index <= 1 Then Return "offered-new-drive-offer"
        Return "offered-new-drive-offer." & index.ToString(CultureInfo.InvariantCulture)
    End Function

    Public Function StateSummaryText(snap As OfferedSnapshot, lang As String) As String
        If snap Is Nothing Then Return ""
        If snap.State = OfferedStateKind.Untouched Then
            Return ExchangeTexts.T("exch.offered.state.untouched", lang)
        End If
        If snap.StartedFromPreLink Then
            Return ExchangeTexts.T("exch.offered.state.preLink", lang)
        End If
        Return ExchangeTexts.T("exch.offered.state.edited", lang)
    End Function

    ' Concise subtitle under the entry name: avoids repeating HostPath when it equals Name.
    Public Function EntryMetaLine(entry As OfferedEntry, lang As String) As String
        If entry Is Nothing Then Return ""
        Dim parts As New List(Of String)(3)
        parts.Add(ExchangeTexts.T(If(entry.IsDrive, "exch.offered.badge.drive", "exch.offered.badge.folder"), lang))
        If entry.PinProtected Then parts.Add(ExchangeTexts.T("exch.offered.badge.pin", lang))
        Dim host = If(entry.HostPath, "").Trim()
        If host.Length > 0 AndAlso Not String.Equals(host, If(entry.Name, "").Trim(), StringComparison.OrdinalIgnoreCase) Then
            parts.Add(host)
        End If
        Return String.Join("  -  ", parts)
    End Function

    Public Function FolderDisplayName(folderPath As String) As String
        Dim norm = OfferedPathGuard.NormalizePath(folderPath)
        If norm.Length = 0 Then Return If(folderPath, "").Trim()
        If OfferedPathGuard.IsDriveRoot(norm) Then Return norm
        Dim leaf = Path.GetFileName(Path.TrimEndingDirectorySeparator(norm))
        Return If(String.IsNullOrWhiteSpace(leaf), norm, leaf)
    End Function

    Public Function PublishNoteText(folderPath As String, result As OfferedEditResult, lang As String) As String
        If result IsNot Nothing AndAlso result.Ok Then
            Return String.Format(CultureInfo.CurrentCulture,
                                 ExchangeTexts.T("exch.offered.published.note", lang),
                                 FolderDisplayName(folderPath))
        End If
        If result IsNot Nothing AndAlso Not String.IsNullOrWhiteSpace(result.ErrorText) Then
            Return result.ErrorText
        End If
        Return ExchangeTexts.T("exch.offered.action.failed", lang)
    End Function

    ' Local folder check for right-click "Publish folder" in Personal mode: allows drive roots
    ' (unlike strict ExchangePublish.IsPublishable) and lets ExchangeOffered refuse blocked stores.
    Public Function IsLocalFolderCandidate(folder As String) As Boolean
        If String.IsNullOrWhiteSpace(folder) Then Return False
        Dim canonical = ""
        Dim refusal = OfferedPathRefusal.None
        If Not OfferedPathGuard.ValidateOfferedRoot(folder, canonical, refusal) Then Return False
        Try
            If Not Directory.Exists(canonical) Then Return False
            Dim root = Path.GetPathRoot(canonical)
            If String.IsNullOrEmpty(root) Then Return False
            Return New DriveInfo(root).DriveType <> DriveType.Network
        Catch ex As Exception When TypeOf ex Is IOException OrElse TypeOf ex Is UnauthorizedAccessException OrElse
                                   TypeOf ex Is ArgumentException OrElse TypeOf ex Is NotSupportedException
            Return False
        End Try
    End Function

End Module
