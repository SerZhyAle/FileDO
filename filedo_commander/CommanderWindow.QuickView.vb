Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' Ctrl+Q opposite-panel quick view and Ctrl+Shift+Q separate quick-view window
' (FILEDO-0714, phase P07 of FILEDO-0384).
'
' Opposite-panel quick view replaces the opposite PanelHost's slot in PanelsGrid while keeping
' the underlying PanelHost instance hidden (Visibility.Collapsed), so tabs, marks, scroll position,
' watches and view mode are preserved untouched and restored instantaneously on the second Ctrl+Q.
Partial Public NotInheritable Class CommanderWindow

    Private _quickViewHost As QuickViewControl
    Private _quickViewSide As Boolean?
    Private _quickViewWindow As QuickViewWindow

    Friend ReadOnly Property IsQuickViewOpen As Boolean
        Get
            Return _quickViewSide.HasValue
        End Get
    End Property

    Friend ReadOnly Property QuickViewOnRight As Boolean?
        Get
            Return _quickViewSide
        End Get
    End Property

    Friend ReadOnly Property QuickViewPane As QuickViewControl
        Get
            Return _quickViewHost
        End Get
    End Property

    Friend ReadOnly Property ActiveQuickViewWindow As QuickViewWindow
        Get
            Return _quickViewWindow
        End Get
    End Property

    Private Sub InitQuickView()
        If _quickViewHost IsNot Nothing Then Return
        _quickViewHost = New QuickViewControl(AddressOf Role, LanguageCode, AddressOf FileDoExe, showClose:=True) With {
            .Visibility = Visibility.Collapsed,
            .PreviewMode = AddressOf QuickViewPreviewMode
        }
        AddHandler _quickViewHost.CloseRequested, Sub() CloseQuickView()
        PanelsGrid.Children.Add(_quickViewHost)
    End Sub

    Private Function QuickViewPreviewMode() As String
        Return _store.SharedPart.GetString(SettingsPageViewer.KeyQuickViewMode, "")
    End Function

    Private Sub AttachQuickViewActions()
        Attach("view.quick", Sub(c) ToggleQuickView())
        Actions.Find("view.quick").IsChecked = Function() _quickViewSide.HasValue
        Attach("view.quickWindow", Sub(c) OpenQuickViewWindow())
    End Sub

    ' Toggles live quick view in the opposite panel slot; a second call restores the hidden panel.
    Friend Sub ToggleQuickView(Optional immediate As Boolean = False)
        InitQuickView()
        If _quickViewSide.HasValue Then
            CloseQuickView()
            Return
        End If
        _quickViewSide = Not _rightActive
        ApplyLayout(_stacked, _ratio)
        SyncQuickView(immediate)
    End Sub

    Friend Sub CloseQuickView()
        If Not _quickViewSide.HasValue Then Return
        _quickViewSide = Nothing
        _quickViewHost?.CancelPending()
        ApplyLayout(_stacked, _ratio)
    End Sub

    ' Opens or focuses the separate non-blocking quick-view window tracking the active cursor.
    Friend Function OpenQuickViewWindow(Optional showWindow As Boolean = True, Optional immediate As Boolean = False) As QuickViewWindow
        If _quickViewWindow IsNot Nothing AndAlso Not _quickViewWindow.IsDetached Then
            _quickViewWindow.ShowItem(CurrentQuickViewTargetPath(), immediate)
            If showWindow AndAlso _quickViewWindow.IsVisible Then
                _quickViewWindow.Activate()
            ElseIf showWindow Then
                _quickViewWindow.Show()
            End If
            Return _quickViewWindow
        End If

        Dim win As New QuickViewWindow(AddressOf Role, LanguageCode, AddressOf FileDoExe) With {
            .FontFamily = FontFamily
        }
        If IsLoaded Then win.Owner = Me
        _quickViewWindow = win
        AddHandler win.Closed, Sub()
                                   win.Detach()
                                   If _quickViewWindow Is win Then _quickViewWindow = Nothing
                               End Sub
        win.ShowItem(CurrentQuickViewTargetPath(), immediate)
        If showWindow Then win.Show()
        Return win
    End Function

    ' Resolves the filesystem path for the active panel's cursor item (or Nothing on ".." / empty).
    Friend Function CurrentQuickViewTargetPath() As String
        Dim host = If(_quickViewSide.HasValue,
                      If(_quickViewSide.Value, LeftHost, RightHost),
                      ActiveHost)
        If host Is Nothing Then Return Nothing
        Dim item = host.View.List.CursorItem
        If item Is Nothing OrElse item.IsParent Then Return Nothing
        If Not String.IsNullOrEmpty(item.FullPath) Then Return item.FullPath
        Dim folder = host.View.Folder
        If String.IsNullOrEmpty(folder) Then Return Nothing
        Try
            Return Path.Combine(folder, item.Name)
        Catch
            Return Nothing
        End Try
    End Function

    ' Syncs the opposite-panel quick view and/or separate quick-view window with the source cursor.
    Friend Sub SyncQuickView(Optional immediate As Boolean = False)
        If Not _quickViewSide.HasValue AndAlso (_quickViewWindow Is Nothing OrElse _quickViewWindow.IsDetached) Then
            Return
        End If
        Dim target = CurrentQuickViewTargetPath()
        If _quickViewSide.HasValue AndAlso _quickViewHost IsNot Nothing Then
            _quickViewHost.ShowPath(target, immediate)
        End If
        If _quickViewWindow IsNot Nothing AndAlso Not _quickViewWindow.IsDetached Then
            _quickViewWindow.ShowItem(target, immediate)
        End If
    End Sub

    ' Places _quickViewHost in the opposite panel's grid cell and hides that PanelHost cleanly.
    Private Sub ApplyQuickViewLayout(stacked As Boolean)
        If _quickViewHost Is Nothing Then Return
        If Not _quickViewSide.HasValue Then
            _quickViewHost.Visibility = Visibility.Collapsed
            Return
        End If

        Dim qvRight = _quickViewSide.Value
        Dim qvPanelShown = If(qvRight, _rightShown, _leftShown)
        If Not qvPanelShown Then
            _quickViewHost.Visibility = Visibility.Collapsed
            Return
        End If

        Dim replacedHost = If(qvRight, RightHost, LeftHost)
        replacedHost.Visibility = Visibility.Collapsed
        _quickViewHost.Visibility = Visibility.Visible
        Dim slotIndex = If(qvRight, 2, 0)
        Grid.SetColumn(_quickViewHost, If(stacked, 0, slotIndex))
        Grid.SetRow(_quickViewHost, If(stacked, slotIndex, 0))
    End Sub

    Friend Sub ApplyQuickViewTheme()
        _quickViewHost?.ApplyTheme(AddressOf Role)
        If _quickViewWindow IsNot Nothing AndAlso Not _quickViewWindow.IsDetached Then
            _quickViewWindow.ApplyTheme(AddressOf Role)
        End If
    End Sub

    Private Sub CleanupQuickViewOnClose()
        _quickViewHost?.Dispose()
        Dim win = _quickViewWindow
        _quickViewWindow = Nothing
        If win IsNot Nothing Then
            win.Detach()
            Try
                If win.IsVisible Then win.Close()
            Catch
            End Try
        End If
    End Sub

End Class
