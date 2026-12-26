Option Strict On
Option Explicit On
Option Infer On

' FILEDO-0715 (M4 P09): Ctrl+B / Ctrl+Shift+B branch view command wiring on CommanderWindow.
' Actions remain held (|4|) in CommanderActions.vb and unbound in KeySchemes.vb until P11 (FILEDO-0717).
Partial Public NotInheritable Class CommanderWindow

    Private Sub AttachBranchViewActions()
        Attach("view.branch", Sub(c) ToggleBranchView(If(c.Host, ActiveHost)))
        Actions.Find("view.branch").IsChecked = Function() ActiveHost.View.IsBranchView AndAlso Not ActiveHost.View.Branch.IsSelectedScope
        Attach("view.branchSelected", Sub(c) ToggleBranchViewSelected(If(c.Host, ActiveHost)))
        Actions.Find("view.branchSelected").IsChecked = Function() ActiveHost.View.IsBranchView AndAlso ActiveHost.View.Branch.IsSelectedScope
    End Sub

    ' Ctrl+B: toggles flat recursive branch view of the current folder, or restores the normal folder view.
    Friend Sub ToggleBranchView(host As PanelHost, Optional options As BranchViewOptions = Nothing)
        If host Is Nothing Then Return
        If host.View.IsBranchView Then
            host.View.ExitBranchView(True)
            Return
        End If
        Dim folder = host.View.Folder
        If Not BranchViewScanner.CanBranch(folder) Then
            ShowNote(host, TT("branch.unsupported"))
            Return
        End If
        Dim cursorName = host.View.List.CursorItem?.Name
        Dim pending = host.View.BeginBranchView(folder, {folder}, False, options, cursorName)
    End Sub

    ' Ctrl+Shift+B: toggles flat recursive branch view scoped to the selected folders (or cursor folder).
    Friend Sub ToggleBranchViewSelected(host As PanelHost, Optional options As BranchViewOptions = Nothing)
        If host Is Nothing Then Return
        If host.View.IsBranchView AndAlso host.View.Branch.IsSelectedScope Then
            host.View.ExitBranchView(True)
            Return
        End If
        Dim folder = host.View.Folder
        Dim errorKey As String = Nothing
        Dim scope = BranchViewScanner.ResolveSelectedScope(folder, host.View.List.Items, host.View.List.CursorItem, errorKey)
        If scope.Count = 0 Then
            ShowNote(host, TT(If(String.IsNullOrEmpty(errorKey), "branch.noFolder", errorKey)))
            Return
        End If
        Dim cursorName = host.View.List.CursorItem?.Name
        Dim pending = host.View.BeginBranchView(folder, scope, True, options, cursorName)
    End Sub

End Class
