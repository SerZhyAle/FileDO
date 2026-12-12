Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.IO
Imports System.Text
Imports System.Threading
Imports System.Threading.Tasks
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' Small disk dialogs on Sza.UiKit (DiskSmallDialog base, DiskPasswordDialog, DiskMountAsDialog,
' DiskNameDialog, DiskShareDialog). Ports filedo_win_vb/DiskDialogs.vb and DiskSharing.vb:DiskShareDialog.
Public Module DiskSmallDialogs

    Public NotInheritable Class DiskPasswordSession
        Private _captured As String = Nothing

        Public Sub SetSecret(value As String)
            _captured = value
        End Sub

        Public Function TakePassword() As String
            Dim p = If(_captured, "")
            _captured = Nothing
            Return p
        End Function
    End Class

    Public NotInheritable Class MountAsResult
        Public Property Accepted As Boolean
        Public Property Letter As String = ""
        Public Property MountReadOnly As Boolean
    End Class

    Public NotInheritable Class ShareDialogResult
        Public Property Accepted As Boolean
        Public Property Options As DiskOptions = New DiskOptions()
        Public Property OpenNow As Boolean
        Public Property DisableLocalAuto As Boolean
    End Class

    Public Function CreateSmallEditor(id As String, title As String, intro As String,
                                      rows As IEnumerable(Of SettingBase), saveCaption As String,
                                      saveFn As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)),
                                      Optional validateFn As Func(Of DraftValues, DraftResult) = Nothing,
                                      Optional draft As DraftValues = Nothing,
                                      Optional initialFocus As String = Nothing,
                                      Optional destructiveSafeDefault As Boolean = False) As EditorDialog
        Dim allRows As New List(Of SettingBase)()
        If Not String.IsNullOrEmpty(intro) Then
            allRows.Add(New InfoSetting("intro", "") With {.Value = Function() intro})
        End If
        If rows IsNot Nothing Then allRows.AddRange(rows)

        Dim grp As New SettingGroup("body", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = allRows.ToArray()
        }

        Dim dlg As New EditorDialog(id, title, {grp}, saveFn) With {
            .Width = DialogWidth.Medium,
            .SaveCaption = saveCaption,
            .Draft = If(draft, New DraftValues()),
            .Validate = validateFn,
            .InitialFocus = initialFocus
        }
        If destructiveSafeDefault Then
            dlg.SaveIsDestructive = Function(v) True
        End If
        Return dlg
    End Function

    ' ---- DiskPasswordDialog (FILEDO_SHELL_CRED only) ----

    Public Function BuildPasswordDialog(dict As Dictionary(Of String, String), diskName As String,
                                        session As DiskPasswordSession) As SecretDialog
        Dim body = Localization.Format(TM(dict, "vd_mgr_pw_text_fmt"), diskName)
        Return New SecretDialog("disk-password",
                                T(dict, "vd_mgr_pw_title"),
                                body,
                                Function(secret, ct)
                                    If String.IsNullOrEmpty(secret) Then
                                        Return Task.FromResult(T(dict, "vd_mgr_pw_note"))
                                    End If
                                    session?.SetSecret(secret)
                                    Return Task.FromResult(Of String)(Nothing)
                                End Function) With {
            .Width = DialogWidth.Medium,
            .FieldCaption = T(dict, "shell_lbl_password"),
            .Hint = T(dict, "vd_mgr_pw_note"),
            .Confirm = False,
            .MinLength = 1,
            .AcceptCaption = T(dict, "vd_mgr_btn_continue"),
            .EmptyNotice = T(dict, "vd_mgr_pw_note")
        }
    End Function

    Public Function ShowPasswordDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String),
                                       diskName As String, ByRef passwordOut As String) As Boolean
        passwordOut = ""
        Dim session As New DiskPasswordSession()
        Dim spec = BuildPasswordDialog(dict, diskName, session)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome IsNot Nothing AndAlso outcome.IsAffirmative Then
            passwordOut = session.TakePassword()
            Return passwordOut <> ""
        End If
        session.TakePassword()
        Return False
    End Function

    ' ---- DiskMountAsDialog ----

    Public Function FreeLetters() As List(Of String)
        Dim used As New HashSet(Of Char)()
        Try
            For Each d In DriveInfo.GetDrives()
                If d.Name.Length > 0 Then used.Add(Char.ToUpperInvariant(d.Name(0)))
            Next
        Catch ex As Exception
            ShellLog.Write("list drive letters", ex)
        End Try
        Dim out As New List(Of String)()
        For c = AscW("D"c) To AscW("Z"c)
            If Not used.Contains(ChrW(c)) Then out.Add(ChrW(c) & ":")
        Next
        Return out
    End Function

    Public Function BuildMountAsDialog(dict As Dictionary(Of String, String), diskName As String) As EditorDialog
        Dim draft As New DraftValues()
        draft.SetValue("letter", "")
        draft.SetValue("readonly", False)

        Dim letterSetting As New ChoiceSetting("letter", T(dict, "vd_lbl_letter")) With {
            .Style = ChoiceStyle.DropDown,
            .Choices = Function()
                           Dim items As New List(Of ChoiceItem) From {New ChoiceItem("", T(dict, "vd_letter_auto"))}
                           For Each l In FreeLetters()
                               items.Add(New ChoiceItem(l, l))
                           Next
                           Return items.ToArray()
                       End Function,
            .Read = Function() "",
            .Write = Sub(v)
                     End Sub
        }
        Dim roSetting As New BoolSetting("readonly", T(dict, "vd_opt_ro")) With {
            .Read = Function() False,
            .Write = Sub(v)
                     End Sub
        }
        Return CreateSmallEditor("disk-mount-as",
                                 T(dict, "vd_mgr_act_mount_as"),
                                 Localization.Format(TM(dict, "vd_mgr_mountas_text_fmt"), diskName),
                                 {letterSetting, roSetting},
                                 T(dict, "vd_mgr_btn_mount"),
                                 Function(vals, ct) Task.FromResult(DraftResult.Applied),
                                 draft:=draft,
                                 initialFocus:="letter")
    End Function

    Public Function ShowMountAsDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String), diskName As String) As MountAsResult
        Dim spec = BuildMountAsDialog(dict, diskName)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative Then
            Return New MountAsResult With {.Accepted = False}
        End If
        Dim letter = If(outcome.Values?.[Get](Of String)("letter"), "")
        Dim ro = outcome.Values IsNot Nothing AndAlso outcome.Values.[Get](Of Boolean)("readonly")
        Return New MountAsResult With {.Accepted = True, .Letter = letter, .MountReadOnly = ro}
    End Function

    ' ---- DiskNameDialog ----

    Public Function SuggestDiskName(baseName As String, takenNames As HashSet(Of String)) As String
        Dim b = If(baseName, "").Trim()
        If DiskStates.IsUsableName(b) AndAlso (takenNames Is Nothing OrElse Not takenNames.Contains(b)) Then Return b
        Dim sb As New StringBuilder()
        For Each ch In b
            If (ch >= "A"c AndAlso ch <= "Z"c) OrElse (ch >= "a"c AndAlso ch <= "z"c) OrElse
               (ch >= "0"c AndAlso ch <= "9"c) OrElse ch = "_"c OrElse ch = "-"c Then
                sb.Append(ch)
            Else
                sb.Append("-"c)
            End If
        Next
        Dim s = sb.ToString().Trim("-"c, "_"c)
        If s = "" Then s = "disk"
        If s.Length > 36 Then s = s.Substring(0, 36)
        If Not DiskStates.IsUsableName(s) Then s = "disk"
        Dim candidate = s
        Dim n = 2
        While takenNames IsNot Nothing AndAlso takenNames.Contains(candidate) AndAlso n < 1000
            candidate = s & "-" & n.ToString(CultureInfo.InvariantCulture)
            n += 1
        End While
        Return candidate
    End Function

    Public Function ValidateDiskName(dict As Dictionary(Of String, String), rawName As String,
                                     takenNames As HashSet(Of String)) As String
        Dim n = If(rawName, "").Trim()
        If Not DiskStates.IsUsableName(n) Then Return T(dict, "vd_mgr_add_bad_name")
        If takenNames IsNot Nothing AndAlso takenNames.Contains(n) Then
            Return Localization.Format(T(dict, "vd_mgr_add_taken_fmt"), n)
        End If
        Return ""
    End Function

    Public Function BuildNameDialog(dict As Dictionary(Of String, String), path As String, proposal As String,
                                    takenNames As HashSet(Of String)) As EditorDialog
        Dim taken = If(takenNames, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
        Dim draft As New DraftValues()
        draft.SetValue("name", If(proposal, ""))

        Dim nameRow As New TextSetting("name", T(dict, "vd_mgr_add_name")) With {
            .MaxLength = 40,
            .LtrValue = True,
            .Read = Function() If(proposal, ""),
            .Write = Sub(v)
                     End Sub,
            .Validate = Function(v)
                            Dim err = ValidateDiskName(dict, v, taken)
                            Return If(err = "", Nothing, err)
                        End Function
        }
        Dim statusRow As New InfoSetting("verdict", "") With {
            .Value = Function()
                         Dim current = If(draft.IsChanged("name"), draft.[Get](Of String)("name"), If(proposal, ""))
                         Dim err = ValidateDiskName(dict, current, taken)
                         Return If(err = "", T(dict, "vd_mgr_add_name_ok"), err)
                     End Function,
            .Tone = Function()
                        Dim current = If(draft.IsChanged("name"), draft.[Get](Of String)("name"), If(proposal, ""))
                        Return If(ValidateDiskName(dict, current, taken) = "", Tone.Ok, Tone.Warning)
                    End Function
        }
        Return CreateSmallEditor("disk-name",
                                 T(dict, "vd_mgr_add_title"),
                                 Localization.Format(TM(dict, "vd_mgr_add_text_fmt"), IO.Path.GetFileName(If(path, ""))),
                                 {nameRow, statusRow},
                                 T(dict, "vd_mgr_btn_add_ok"),
                                 Function(vals, ct) Task.FromResult(DraftResult.Applied),
                                 validateFn:=Function(vals)
                                                 Dim err = ValidateDiskName(dict, vals.[Get](Of String)("name"), taken)
                                                 Return If(err = "", DraftResult.Applied, DraftResult.Refused(err, "name"))
                                             End Function,
                                 draft:=draft,
                                 initialFocus:="name")
    End Function

    Public Function ShowNameDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String), path As String,
                                   proposal As String, takenNames As HashSet(Of String)) As String
        Dim spec = BuildNameDialog(dict, path, proposal, takenNames)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative Then Return ""
        Return If(outcome.Values?.[Get](Of String)("name"), "").Trim()
    End Function

    ' ---- DiskShareDialog ----

    Public Function ValidateShareChoices(record As DiskRecord, rootName As String, disableAuto As Boolean) As Boolean
        Dim name = If(rootName, "").Trim()
        If name.Length = 0 OrElse name = "." OrElse name = ".." Then Return False
        If name.Any(Function(c) Char.IsControl(c) OrElse "/\:".IndexOf(c) >= 0) Then Return False
        If record IsNot Nothing AndAlso record.AutoMount AndAlso Not disableAuto Then Return False
        Return True
    End Function

    Public Function BuildShareDialog(dict As Dictionary(Of String, String), record As DiskRecord) As EditorDialog
        Dim r = If(record, New DiskRecord())
        Dim isSealed = String.Equals(r.Profile, "sealed", StringComparison.OrdinalIgnoreCase)
        Dim draft As New DraftValues()
        draft.SetValue("root", r.BaseName)
        draft.SetValue("ro", isSealed)
        draft.SetValue("open-now", False)
        draft.SetValue("disable-auto", False)

        Dim rows As New List(Of SettingBase) From {
            New TextSetting("root", T(dict, "vd_share_root")) With {
                .MaxLength = 64,
                .LtrValue = True,
                .Read = Function() r.BaseName,
                .Write = Sub(v)
                         End Sub
            },
            New BoolSetting("ro", T(dict, "vd_share_read_only")) With {
                .Read = Function() isSealed,
                .Write = Sub(v)
                         End Sub,
                .EnabledWhen = Function() Not isSealed,
                .DisabledReason = Function() T(dict, "vd_note_seal")
            },
            New BoolSetting("open-now", T(dict, "vd_share_open_now")) With {
                .Read = Function() False,
                .Write = Sub(v)
                         End Sub
            }
        }
        If r.IsMounted Then
            rows.Add(New InfoSetting("transfer-note", "") With {
                .Value = Function() Localization.Format(T(dict, "vd_share_transfer_fmt"), r.Letter),
                .Tone = Function() Tone.Info
            })
        End If
        If r.AutoMount Then
            rows.Add(New BoolSetting("disable-auto", T(dict, "vd_share_disable_auto")) With {
                .Read = Function() False,
                .Write = Sub(v)
                         End Sub
            })
        End If
        rows.Add(New InfoSetting("policy-note", "") With {
            .Value = Function() T(dict, "vd_share_policy")
        })

        Dim validateFn As Func(Of DraftValues, DraftResult) =
            Function(vals)
                Dim rootVal = If(vals.[Get](Of String)("root"), "")
                Dim disableAutoVal = vals.[Get](Of Boolean)("disable-auto")
                If Not ValidateShareChoices(r, rootVal, disableAutoVal) Then
                    Dim targetRow = If(r.AutoMount AndAlso Not disableAutoVal, "disable-auto", "root")
                    Return DraftResult.Refused(T(dict, "vd_share_policy"), targetRow)
                End If
                Return DraftResult.Applied
            End Function

        Return CreateSmallEditor("disk-share",
                                 T(dict, "vd_share_register"),
                                 Localization.Format(TM(dict, "vd_share_consent_fmt"), r.BaseName, r.Path),
                                 rows,
                                 T(dict, "vd_mgr_btn_continue"),
                                 Function(vals, ct) Task.FromResult(validateFn(vals)),
                                 validateFn:=validateFn,
                                 draft:=draft,
                                 destructiveSafeDefault:=True)
    End Function

    Public Function ShowShareDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String), record As DiskRecord) As ShareDialogResult
        Dim spec = BuildShareDialog(dict, record)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative Then
            Return New ShareDialogResult With {.Accepted = False}
        End If
        Dim vals = outcome.Values
        Dim rootName = If(vals?.[Get](Of String)("root"), "").Trim()
        Dim ro = (vals IsNot Nothing AndAlso vals.[Get](Of Boolean)("ro")) OrElse
                 String.Equals(record.Profile, "sealed", StringComparison.OrdinalIgnoreCase)
        Dim openNow = vals IsNot Nothing AndAlso vals.[Get](Of Boolean)("open-now")
        Dim disableAuto = vals IsNot Nothing AndAlso vals.[Get](Of Boolean)("disable-auto")
        Return New ShareDialogResult With {
            .Accepted = True,
            .Options = New DiskOptions With {.Name = rootName, .ReadOnly = ro},
            .OpenNow = openNow,
            .DisableLocalAuto = disableAuto
        }
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Private Function TM(dict As Dictionary(Of String, String), key As String) As String
        Return Localization.Multiline(T(dict, key))
    End Function

End Module
