Option Strict On
Option Explicit On
Option Infer On

' The Settings window's openings in the Commander window (FILEDO-0465): "Settings.." first in the
' Configuration (Options) menu and in the command list, and one command per page that the user can
' put on any key. A language or light/dark choice rebuilds this window in place: its panels and
' placement are saved first, so the new window opens where the old one was, at the same folders.
Partial Public NotInheritable Class CommanderWindow

    Private _themeOverride As String
    Private _keepSavedPanels As Boolean
    Private _keepSavedPlacement As Boolean

    Friend ReadOnly Property Store As SettingsStore
        Get
            Return _store
        End Get
    End Property

    Private Sub AttachSettingsActions()
        Attach("app.settings", Sub(c) OpenSettings())
        If Not CommanderPlace.IsStoreBuild() Then Attach("app.restartAdmin", Sub(c) RestartAsAdmin())
        For Each page In CommanderSettings.Pages
            Dim id = page.Id
            Attach(CommanderSettings.PageCommandId(id), Sub(c) OpenSettings(id))
        Next
    End Sub

    Friend Sub OpenSettings(Optional pageId As String = Nothing, Optional rowId As String = Nothing)
        CommanderSettings.Open(Me, pageId, rowId)
    End Sub

    ' Shows the language and theme now in force: a new window over the same settings replaces this one.
    Friend Sub Rebuild()
        ReplaceWindow(_store)
    End Sub

    ' A new window over the given settings takes this one's place (FILEDO-0471: the folder may have
    ' moved). The window now in force; this one when it is not on screen.
    Friend Function ReplaceWindow(store As SettingsStore) As CommanderWindow
        If Not IsVisible Then Return Me
        SavePlacement()
        SavePanels()
        If store IsNot _store Then
            _keepSavedPanels = True
            CommanderSettings.UseStore(store)
        End If
        Dim fresh As New CommanderWindow(store, _themeOverride)
        If Application.Current IsNot Nothing AndAlso Application.Current.MainWindow Is Me Then Application.Current.MainWindow = fresh
        CommanderSettings.Rehome(fresh, Sub() Close())
        Return fresh
    End Function

    ' FILEDO-0470: Commander again as administrator over the same settings folder; this window ends
    ' only when Windows started the new one.
    Friend Sub RestartAsAdmin()
        ' FILEDO-0557: the menu, the command list and keys meet the Settings row's gate here.
        Dim refusal = CommanderPlace.AdminRefusalHere()
        If refusal IsNot Nothing Then
            ShowNote(ActiveHost, refusal)
            Return
        End If
        SavePlacement()
        SavePanels()
        If CommanderPlace.RestartElevated(_store.Folder) Then Close()
    End Sub

    ' FILEDO-0470: after a take-over or its Undo wrote this window's panels, a new window shows them;
    ' the closing one does not save its panels over what was written.
    Friend Sub ReloadFromStore()
        If Not IsVisible Then Return
        SavePlacement()
        _keepSavedPanels = True
        Dim fresh As New CommanderWindow(_store, _themeOverride)
        If Application.Current IsNot Nothing AndAlso Application.Current.MainWindow Is Me Then Application.Current.MainWindow = fresh
        CommanderSettings.Rehome(fresh, Sub() Close())
    End Sub

    ' Rebuilds the window after resetting settings or interface without overwriting the reset
    ' placement or panel layout when the old window closes.
    Friend Function ReloadAfterReset() As CommanderWindow
        If Not IsVisible Then Return Me
        _keepSavedPlacement = True
        _keepSavedPanels = True
        Dim fresh As New CommanderWindow(_store, _themeOverride)
        If Application.Current IsNot Nothing AndAlso Application.Current.MainWindow Is Me Then Application.Current.MainWindow = fresh
        CommanderSettings.Rehome(fresh, Sub() Close())
        Return fresh
    End Function

    Friend Sub ShowNoteText(text As String)
        ShowNote(ActiveHost, text)
    End Sub

End Class
