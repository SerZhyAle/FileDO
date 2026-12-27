Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' FILEDO-0716 (M4 P10): Alt+F7 / Alt+Shift+F7 non-blocking Search window wiring on CommanderWindow.
' Search actions are registered at M1 and bound in KeySchemes.vb.
Partial Public NotInheritable Class CommanderWindow

    Private _searchWindow As SearchWindow
    Private ReadOnly _apartSearchWindows As New List(Of SearchWindow)()

    Friend ReadOnly Property ActiveSearchWindow As SearchWindow
        Get
            Return _searchWindow
        End Get
    End Property

    Friend ReadOnly Property ApartSearchWindowCount As Integer
        Get
            Return _apartSearchWindows.Count
        End Get
    End Property

    Private Sub AttachSearchActions()
        Attach("find.files", Sub(c) OpenSearchWindow(apart:=False))
        Attach("find.filesApart", Sub(c) OpenSearchWindow(apart:=True))
    End Sub

    ' Opens the non-blocking Search window (reusable instance for Alt+F7, independent instance for Alt+Shift+F7).
    Friend Function OpenSearchWindow(Optional apart As Boolean = False, Optional showWindow As Boolean = True) As SearchWindow
        If Not apart AndAlso _searchWindow IsNot Nothing Then
            If showWindow Then
                If Not _searchWindow.IsVisible Then _searchWindow.Show()
                _searchWindow.Activate()
            End If
            Return _searchWindow
        End If

        Dim initialFolder = ActiveHost?.View.Folder
        If String.IsNullOrEmpty(initialFolder) OrElse WorkingListStore.IsWorkingListPath(initialFolder) Then
            initialFolder = Environment.GetFolderPath(Environment.SpecialFolder.UserProfile)
        End If

        Dim win As New SearchWindow(AddressOf Role, LanguageCode, initialFolder, AddressOf FileDoExe, apart, ColumnRegistry) With {
            .FontFamily = FontFamily
        }
        ApplySearchChoices(win)
        If IsLoaded Then win.Owner = Me
        AddHandler win.GoToFolderRequested, Sub(targetPath) JumpToSearchResult(targetPath)
        AddHandler win.FeedToListRequested, Sub(paths) FeedSearchResultsToList(win, paths)
        AddHandler win.EverythingSearchRequested, Sub(folder, pattern) HandoffSearchToEverything(folder, pattern)

        If apart Then
            _apartSearchWindows.Add(win)
            AddHandler win.Closed, Sub()
                                       _apartSearchWindows.Remove(win)
                                       If IsVisible Then Activate()
                                       FocusPanel(ActiveHost)
                                   End Sub
        Else
            _searchWindow = win
            AddHandler win.Closed, Sub()
                                       If _searchWindow Is win Then _searchWindow = Nothing
                                       If IsVisible Then Activate()
                                       FocusPanel(ActiveHost)
                                   End Sub
        End If

        If showWindow Then win.Show()
        Return win
    End Function

    ' The searches saved in the Search window, kept with Commander's other settings (FILEDO-0384).
    Friend ReadOnly Property SavedSearches As SavedSearchStore
        Get
            Return New SavedSearchStore(Path.Combine(_store.Folder, SavedSearchStore.FileName))
        End Get
    End Property

    Private Sub ApplySearchChoices(win As SearchWindow)
        win.UseChoices(SavedSearches,
                       _store.SharedPart.GetFlag(SettingsPageSearch.KeyEverything, False),
                       _store.SharedPart.GetString(SettingsPageSearch.KeyEncoding, ""))
    End Sub

    ' A choice of Settings > Search was changed: open search windows take it at once.
    Friend Sub SearchChoicesChanged()
        If _searchWindow IsNot Nothing Then ApplySearchChoices(_searchWindow)
        For Each win In _apartSearchWindows
            ApplySearchChoices(win)
        Next
    End Sub

    ' Navigates the active Commander panel to the result's parent folder and highlights the file
    ' (or container folder + archive filename for `.zip` entries).
    Friend Function JumpToSearchResult(targetPath As String) As Boolean
        Dim target = SearchEngine.ResolveJumpTarget(targetPath)
        If String.IsNullOrEmpty(target.Folder) Then Return False
        Dim host = ActiveHost
        If host Is Nothing Then Return False
        If Not Directory.Exists(target.Folder) Then Return False
        host.NavigateTo(target.Folder, target.ItemName)
        If IsVisible Then Activate()
        FocusPanel(host)
        Return True
    End Function

    ' Populates a working list tab in the active panel with the Search window's result paths.
    Friend Function FeedSearchResultsToList(win As SearchWindow, paths As IReadOnlyList(Of String)) As WorkingList
        If paths Is Nothing OrElse paths.Count = 0 Then Return Nothing
        Dim host = ActiveHost
        If host Is Nothing Then Return Nothing
        Dim tabName = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("search.feedTabName", LanguageCode), paths.Count)
        Dim list = FeedToWorkingList(host, tabName, paths, persist:=True,
                                     newTab:=_store.SharedPart.GetString(SettingsPageSearch.KeyFeedMode, "") <> SettingsPageSearch.FeedActivePanel)
        If IsVisible Then Activate()
        FocusPanel(host)
        Return list
    End Function

    ' Hands off a name search from the Search window to Everything.
    Friend Function HandoffSearchToEverything(folder As String, pattern As String) As Boolean
        Dim info = HelperStart("helper.everything", "Everything")
        If info Is Nothing Then Return False
        Dim targetFolder = If(String.IsNullOrWhiteSpace(folder), ActiveHost?.View.Folder, folder)
        Dim args = New List(Of String)()
        If Not String.IsNullOrWhiteSpace(targetFolder) Then
            args.Add("-path")
            args.Add(ArgQuoting.EscapeArg(targetFolder))
        End If
        If Not String.IsNullOrWhiteSpace(pattern) Then
            args.Add("-s")
            args.Add(ArgQuoting.EscapeArg(pattern))
        End If
        info.Arguments = String.Join(" ", args)
        StartHelper(info, "Everything")
        Return True
    End Function

    Friend Sub ApplySearchTheme()
        _searchWindow?.ApplyTheme(AddressOf Role)
        For Each win In _apartSearchWindows.ToList()
            win.ApplyTheme(AddressOf Role)
        Next
    End Sub

    Friend Sub RefreshSearchColumnFields()
        _searchWindow?.RefreshColumnFields()
        For Each win In _apartSearchWindows.ToList()
            win.RefreshColumnFields()
        Next
    End Sub

    Private Sub CleanupSearchOnClose()
        Dim main = _searchWindow
        _searchWindow = Nothing
        If main IsNot Nothing Then
            Try
                main.StopSearch()
                main.Close()
            Catch
            End Try
        End If
        For Each win In _apartSearchWindows.ToList()
            Try
                win.StopSearch()
                win.Close()
            Catch
            End Try
        Next
        _apartSearchWindows.Clear()
    End Sub

End Class
