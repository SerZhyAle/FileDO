Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Controls
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' The saved setups bar at the top of a job page (FILEDO-1069). Picking a setup fills the form and never starts a run.
Public NotInheritable Class SavedSetupBar
    Inherits WrapPanel

    Private ReadOnly _jobId As String
    Private ReadOnly _text As Func(Of String, String)
    Private ReadOnly _owner As Func(Of IntPtr)
    Private ReadOnly _capture As Func(Of KeptJobInput)
    Private ReadOnly _apply As Action(Of KeptJobInput)
    Private ReadOnly _combo As ComboBox
    Private ReadOnly _renameBtn As Button
    Private ReadOnly _deleteBtn As Button
    Private _setups As New List(Of SavedSetup)()
    Private _quiet As Boolean

    Public Sub New(jobId As String, text As Func(Of String, String), owner As Func(Of IntPtr),
                   capture As Func(Of KeptJobInput), apply As Action(Of KeptJobInput))
        _jobId = jobId
        _text = text
        _owner = owner
        _capture = capture
        _apply = apply
        Margin = New Thickness(0, 0, 0, 8)

        Dim lbl = WpfControlKit.MakeLabel(text("shell_setup_label"))
        lbl.VerticalAlignment = VerticalAlignment.Center
        lbl.Margin = New Thickness(0, 2, 6, 2)
        _combo = WpfControlKit.MakeComboBox(text("shell_setup_label"), width:=240)
        _combo.Margin = New Thickness(0, 2, 8, 2)
        Dim saveBtn = WpfControlKit.MakeGlyphButton(text("shell_setup_save"), "action.save", Nothing, New Thickness(0, 2, 8, 2))
        _renameBtn = WpfControlKit.MakeGlyphButton(text("shell_setup_rename"), "action.remember-name", Nothing, New Thickness(0, 2, 8, 2))
        _deleteBtn = WpfControlKit.MakeGlyphButton(text("shell_setup_delete"), "action.delete", Nothing, New Thickness(0, 2, 0, 2))
        AddHandler _combo.SelectionChanged, Sub() OnPicked()
        AddHandler saveBtn.Click, Sub() SaveSetup()
        AddHandler _renameBtn.Click, Sub() RenameSetup()
        AddHandler _deleteBtn.Click, Sub() DeleteSetup()
        Children.Add(lbl)
        Children.Add(_combo)
        Children.Add(saveBtn)
        Children.Add(_renameBtn)
        Children.Add(_deleteBtn)
        Reload("")
    End Sub

    Private ReadOnly Property Picked As SavedSetup
        Get
            Dim at = _combo.SelectedIndex
            Return If(at >= 0 AndAlso at < _setups.Count, _setups(at), Nothing)
        End Get
    End Property

    Private Sub Reload(keepName As String)
        Try
            _setups = SavedSetupStore.Load(_jobId)
        Catch ex As Exception
            ShellLog.Write("saved setups", ex)
            _setups = New List(Of SavedSetup)()
        End Try
        _quiet = True
        _combo.Items.Clear()
        For Each s In _setups
            _combo.Items.Add(s.Name)
        Next
        _combo.SelectedIndex = _setups.FindIndex(Function(s) SavedSetupStore.SameName(s.Name, keepName))
        _quiet = False
        UpdateButtons()
    End Sub

    Private Sub UpdateButtons()
        _renameBtn.IsEnabled = Picked IsNot Nothing
        _deleteBtn.IsEnabled = Picked IsNot Nothing
    End Sub

    Private Sub OnPicked()
        UpdateButtons()
        Dim s = Picked
        If _quiet OrElse s Is Nothing Then Return
        _apply(SavedSetupStore.Clone(s.Input))
    End Sub

    Private Sub SaveSetup()
        Dim current = If(Picked Is Nothing, "", Picked.Name)
        Dim name = AskName(_text("shell_setup_save"), current, Nothing)
        If name = "" Then Return
        Attempt(Sub() SavedSetupStore.Save(_jobId, name, _capture()), name)
    End Sub

    Private Sub RenameSetup()
        Dim s = Picked
        If s Is Nothing Then Return
        Dim oldName = s.Name
        Dim name = AskName(_text("shell_setup_rename"), oldName,
                           Function(n) Not SavedSetupStore.SameName(n, oldName) AndAlso
                                       _setups.Any(Function(x) SavedSetupStore.SameName(x.Name, n)))
        If name = "" Then Return
        Attempt(Sub() SavedSetupStore.Rename(_jobId, oldName, name), name)
    End Sub

    Private Sub DeleteSetup()
        Dim s = Picked
        If s Is Nothing Then Return
        If WpfShellDialogs.Ask(_owner(), "setup-delete", _text("shell_setup_delete"),
                               Localization.Format(_text("shell_setup_delete_fmt"), s.Name),
                               New String() {_text("shell_setup_delete"), _text("shell_btn_cancel")},
                               1, 1, 0, New String() {"action.delete", "action.cancel"}) <> 0 Then Return
        Attempt(Sub() SavedSetupStore.Delete(_jobId, s.Name), "")
    End Sub

    Private Sub Attempt(change As Action, keepName As String)
        Try
            change()
        Catch ex As Exception
            ShellLog.Write("saved setups", ex)
            WpfShellDialogs.Notice(_owner(), _text("shell_setup_label"),
                                   Localization.Format(_text("shell_setup_failed_fmt"), Problems.Cause(ex)))
        End Try
        Reload(keepName)
    End Sub

    ' "" when the person cancels.
    Private Function AskName(title As String, initial As String, taken As Func(Of String, Boolean)) As String
        Dim draft As New DraftValues()
        draft.SetValue("name", initial)
        Dim check As Func(Of DraftValues, DraftResult) =
            Function(vals)
                Dim n = If(vals.[Get](Of String)("name"), "").Trim()
                If n = "" Then Return DraftResult.Refused(_text("shell_setup_need_name"), "name")
                If taken IsNot Nothing AndAlso taken(n) Then Return DraftResult.Refused(_text("shell_setup_name_taken"), "name")
                Return DraftResult.Applied
            End Function
        Dim dlg As New EditorDialog("setup-name", title,
                                    {New SettingGroup("setup-name-group", "") With {
                                        .Collapsible = False,
                                        .InitiallyOpen = True,
                                        .Flow = GroupFlow.OneColumn,
                                        .Rows = {New TextSetting("name", _text("shell_setup_name")) With {
                                                     .MaxLength = 60,
                                                     .Read = Function() initial,
                                                     .Write = Sub(v)
                                                              End Sub}}
                                    }},
                                    Function(vals, ct) Task.FromResult(check(vals))) With {
            .Width = DialogWidth.Medium,
            .Draft = draft,
            .SaveCaption = title,
            .InitialFocus = "name",
            .Validate = check
        }
        Dim outcome = KitDialogs.Show(_owner(), dlg)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative Then Return ""
        Dim chosen = outcome.Values?.[Get](Of String)("name")
        Return If(chosen, initial).Trim()
    End Function

End Class
