Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Automation
Imports System.Windows.Controls
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' Partition dialogs on Sza.UiKit EditorDialog:
' - DiskNewPartitionDialog (embeds custom accessible DiskMapBar control)
' - DiskDestroyPartitionDialog (exact typed name confirmation, Cancel default)
' - DiskAdoptDialog (unregistered FileDO partition picker + validated name)
Public Module DiskPartitionDialogs

    Private Const ShortPassword As Integer = 12

    Public NotInheritable Class NewPartitionSession
        Public ReadOnly Dict As Dictionary(Of String, String)
        Public ReadOnly Doc As VdDisksDoc
        Public ReadOnly TakenNames As HashSet(Of String)
        Public ReadOnly Maps As New List(Of DiskMapBar)()
        Public ReadOnly Draft As New DraftValues()
        Public Property NameTouched As Boolean = False
        Public Property Password As String = ""
        Public Property ConfirmPassword As String = ""
        Private _capturedSecret As String = Nothing
        Public Property AskToCreate As Func(Of QuestionDialog, Integer) = Function(q) WpfShellDialogs.Ask(IntPtr.Zero, q)

        Public Sub New(d As Dictionary(Of String, String), doc As VdDisksDoc, taken As HashSet(Of String))
            Dict = d
            Me.Doc = doc
            TakenNames = If(taken, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))

            Dim disks = If(doc Is Nothing, New List(Of VdDiskInfo)(), doc.Disks)
            For Each disk In disks
                Dim bar As New DiskMapBar(disk, Dict)
                AddHandler bar.SelectionChanged, Sub() OnMapChosen(bar)
                Maps.Add(bar)
            Next
            For Each m In Maps
                For i = 0 To m.Disk.Free.Count - 1
                    If m.SelectFree(i) Then Exit For
                Next
                If m.SelectedExtent IsNot Nothing Then Exit For
            Next

            Draft.SetValue("use-max", True)
            Draft.SetValue("size", "")
            Draft.SetValue("unit", "gib")
            Draft.SetValue("profile", "fast")
            Draft.SetValue("label", "")
            Draft.SetValue("name", DiskSmallDialogs.SuggestDiskName("partition-disk", TakenNames))
        End Sub

        Private Sub OnMapChosen(chosen As DiskMapBar)
            For Each m In Maps
                If m IsNot chosen Then m.ClearSelection()
            Next
            RaiseEvent StateChanged()
        End Sub

        Public Event StateChanged()

        Public Function ChosenMap() As DiskMapBar
            Return Maps.FirstOrDefault(Function(m) m.SelectedExtent IsNot Nothing)
        End Function

        Public ReadOnly Property ChosenDisk As VdDiskInfo
            Get
                Dim m = ChosenMap()
                Return If(m Is Nothing, Nothing, m.Disk)
            End Get
        End Property

        Public ReadOnly Property ChosenExtent As VdExtentInfo
            Get
                Dim m = ChosenMap()
                Return If(m Is Nothing, Nothing, m.SelectedExtent)
            End Get
        End Property

        Public ReadOnly Property DiskGuid As String
            Get
                Dim m = ChosenMap()
                Return If(m Is Nothing, "", m.Disk.Guid)
            End Get
        End Property

        Public ReadOnly Property ChosenName As String
            Get
                Return If(Draft.[Get](Of String)("name"), "").Trim()
            End Get
        End Property

        Public ReadOnly Property Profile As String
            Get
                Dim p = Draft.[Get](Of String)("profile")
                If p = "plain" OrElse p = "vault" Then Return p
                Return "fast"
            End Get
        End Property

        Public Function SizeMiB() As Long
            If Draft.[Get](Of Boolean)("use-max") Then Return 0L
            Dim raw = If(Draft.[Get](Of String)("size"), "").Trim()
            Dim n As Long
            If Not Long.TryParse(raw, NumberStyles.None, CultureInfo.InvariantCulture, n) OrElse n <= 0 Then Return -1L
            If Draft.[Get](Of String)("unit") = "gib" Then
                If n > (Long.MaxValue >> 11) Then Return -1L
                n *= 1024L
            End If
            Return n
        End Function

        Public Function BlockReason() As String
            Dim m = ChosenMap()
            If m Is Nothing Then Return T(Dict, "vd_part_need_extent")
            Dim f = m.SelectedExtent
            Dim mib = SizeMiB()
            If mib < 0 Then Return T(Dict, "vd_part_need_size")
            Dim bytes = If(mib = 0L, (f.Length >> 20) << 20, mib << 20)
            If bytes < PartitionCommands.MinBytes Then Return T(Dict, "vd_part_too_small")
            If bytes > f.Length Then
                Return Localization.Format(T(Dict, "vd_part_too_big_fmt"), DiskStates.SizeText((f.Length >> 20) << 20))
            End If
            Dim label = If(Draft.[Get](Of String)("label"), "").Trim()
            If label.Length > 32 OrElse label.IndexOfAny(New Char() {""""c, "|"c, "\"c, "/"c, ":"c, "*"c, "?"c, "<"c, ">"c}) >= 0 Then
                Return T(Dict, "vd_part_bad_label")
            End If
            Dim nameErr = DiskSmallDialogs.ValidateDiskName(Dict, ChosenName, TakenNames)
            If nameErr <> "" Then Return nameErr
            If Profile = "vault" AndAlso Password = "" Then Return T(Dict, "vd_cred_vault_needs")
            If Password <> ConfirmPassword Then Return T(Dict, "shell_cred_mismatch")
            Return ""
        End Function

        Public Function ChosenSummaryText() As String
            Dim m = ChosenMap()
            If m Is Nothing Then Return T(Dict, "vd_part_none_selected")
            Dim f = m.SelectedExtent
            Return Localization.Format(T(Dict, "vd_part_selected_fmt"),
                                       DiskStates.SizeText(f.Length), m.Disk.Number,
                                       PartitionCommands.Neighbour(m.Disk, f, True, Dict),
                                       PartitionCommands.Neighbour(m.Disk, f, False, Dict))
        End Function

        Public Function ProfileNoteText() As String
            Return T(Dict, If(Profile = "fast", "vd_part_fast_note", "vd_part_residue"))
        End Function

        Public Function CredentialNoteText() As String
            If Password = "" Then
                Return T(Dict, If(Profile = "vault", "vd_cred_vault_needs", "vd_cred_empty_new"))
            End If
            If ConfirmPassword <> Password Then Return T(Dict, "shell_cred_mismatch")
            If Password.Length < ShortPassword Then Return T(Dict, "shell_cred_short")
            Return T(Dict, "vd_cred_ok_new")
        End Function

        Public Function ConfirmSpec() As QuestionDialog
            Dim m = ChosenMap()
            Dim f = m.SelectedExtent
            Dim mib = SizeMiB()
            Dim bytes = If(mib = 0L, (f.Length >> 20) << 20, mib << 20)
            Dim text = Localization.Format(T(Dict, "vd_part_confirm_fmt"),
                                           m.Disk.Number, PartitionCommands.ModelOf(m.Disk, Dict),
                                           If(m.Disk.Bus = "", "-", m.Disk.Bus), DiskStates.SizeText(m.Disk.Size),
                                           "{" & m.Disk.Guid & "}",
                                           PartitionCommands.OffsetText(f.Offset),
                                           PartitionCommands.OffsetText(f.Offset + f.Length),
                                           PartitionCommands.Neighbour(m.Disk, f, True, Dict),
                                           PartitionCommands.Neighbour(m.Disk, f, False, Dict),
                                           DiskStates.SizeText(bytes), Profile, ChosenName)
            Return DestructiveDialogs.CreatePartition(Dict, text)
        End Function

        Public Sub CaptureAndClearPasswords()
            _capturedSecret = Password
            Password = ""
            ConfirmPassword = ""
        End Sub

        Public Sub ClearAllPasswords()
            Password = ""
            ConfirmPassword = ""
            _capturedSecret = Nothing
        End Sub

        Public ReadOnly Property HasCredential As Boolean
            Get
                Return Not String.IsNullOrEmpty(_capturedSecret)
            End Get
        End Property

        Public Function TakePassword() As String
            Dim p = If(_capturedSecret, "")
            _capturedSecret = Nothing
            Return p
        End Function

        Public Function CommandLine() As List(Of String)
            Dim f = ChosenExtent
            If f Is Nothing Then Return Nothing
            Dim hasCred = If(_capturedSecret IsNot Nothing, _capturedSecret <> "", Password <> "")
            Return PartitionCommands.NewPart(DiskGuid, Math.Max(0L, SizeMiB()), f.Offset, Profile,
                                             ChosenName, If(Draft.[Get](Of String)("label"), ""), hasCred)
        End Function
    End Class

    Public Function BuildNewPartitionDialog(dict As Dictionary(Of String, String), doc As VdDisksDoc,
                                            takenNames As HashSet(Of String), ownerHandle As IntPtr,
                                            Optional existingSession As NewPartitionSession = Nothing) As EditorDialog
        Dim sess = If(existingSession, New NewPartitionSession(dict, doc, takenNames))
        sess.AskToCreate = Function(q) WpfShellDialogs.Ask(ownerHandle, q)

        Dim mapsSetting As New CustomSetting("disk-maps", "") With {
            .Create = Function() BuildMapsHost(sess)
        }
        Dim chosenInfo As New InfoSetting("chosen-extent", "") With {
            .Value = Function() sess.ChosenSummaryText()
        }
        Dim maxSetting As New BoolSetting("use-max", T(dict, "vd_part_size_max")) With {
            .Read = Function() sess.Draft.[Get](Of Boolean)("use-max"),
            .Write = Sub(v)
                     End Sub
        }
        Dim sizeSetting As New TextSetting("size", T(dict, "vd_part_lbl_size")) With {
            .LtrValue = True,
            .EnabledWhen = Function() Not sess.Draft.[Get](Of Boolean)("use-max"),
            .Read = Function() sess.Draft.[Get](Of String)("size"),
            .Write = Sub(v)
                     End Sub
        }
        Dim unitSetting As New ChoiceSetting("unit", "") With {
            .Style = ChoiceStyle.DropDown,
            .EnabledWhen = Function() Not sess.Draft.[Get](Of Boolean)("use-max"),
            .Choices = Function() {
                New ChoiceItem("gib", T(dict, "vd_part_unit_gib")),
                New ChoiceItem("mib", T(dict, "vd_part_unit_mib"))
            },
            .Read = Function() sess.Draft.[Get](Of String)("unit"),
            .Write = Sub(v)
                     End Sub
        }
        Dim profileSetting As New ChoiceSetting("profile", T(dict, "vd_part_lbl_profile")) With {
            .Style = ChoiceStyle.Radio,
            .Choices = Function() {
                New ChoiceItem("fast", T(dict, "vd_part_profile_fast")),
                New ChoiceItem("plain", T(dict, "vd_part_profile_plain")),
                New ChoiceItem("vault", T(dict, "vd_part_profile_vault"))
            },
            .Read = Function() sess.Draft.[Get](Of String)("profile"),
            .Write = Sub(v)
                     End Sub
        }
        Dim profileNoteSetting As New InfoSetting("profile-note", "") With {
            .Value = Function() sess.ProfileNoteText()
        }
        Dim labelSetting As New TextSetting("label", T(dict, "vd_part_lbl_label")) With {
            .MaxLength = 32,
            .Read = Function() sess.Draft.[Get](Of String)("label"),
            .Write = Sub(v)
                         If Not sess.NameTouched Then
                             Dim baseName = If(If(v, "").Trim() <> "", v.Trim(), "partition-disk")
                             sess.Draft.SetValue("name", DiskSmallDialogs.SuggestDiskName(baseName, sess.TakenNames))
                         End If
                     End Sub
        }
        Dim nameSetting As New TextSetting("name", T(dict, "vd_part_lbl_name")) With {
            .MaxLength = 40,
            .LtrValue = True,
            .Read = Function() sess.Draft.[Get](Of String)("name"),
            .Write = Sub(v) sess.NameTouched = True
        }
        Dim credSetting As New CustomSetting("credentials", T(dict, "shell_lbl_password")) With {
            .Create = Function() BuildPasswordPanel(sess)
        }
        Dim credNoteSetting As New InfoSetting("cred-note", "") With {
            .Value = Function() sess.CredentialNoteText()
        }
        Dim outOfSightSetting As New InfoSetting("cred-out-of-sight", "") With {
            .Value = Function() T(dict, "shell_cred_out_of_sight")
        }
        Dim factsSetting As New InfoSetting("facts", "") With {
            .Value = Function() TM(dict, "vd_part_facts")
        }
        Dim verdictSetting As New InfoSetting("verdict", "") With {
            .Value = Function() sess.BlockReason(),
            .Tone = Function() If(sess.BlockReason() = "", Tone.Ok, Tone.Warning)
        }

        Dim rows As SettingBase() = {
            New InfoSetting("intro", "") With {.Value = Function() TM(dict, "vd_part_intro")},
            mapsSetting,
            chosenInfo,
            maxSetting,
            sizeSetting,
            unitSetting,
            profileSetting,
            profileNoteSetting,
            labelSetting,
            nameSetting,
            credSetting,
            credNoteSetting,
            outOfSightSetting,
            factsSetting,
            verdictSetting
        }

        Dim validateFn As Func(Of DraftValues, DraftResult) =
            Function(vals)
                Dim err = sess.BlockReason()
                If err <> "" Then Return DraftResult.Refused(err, "verdict")
                Return DraftResult.Applied
            End Function

        Dim saveFn As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)) =
            Function(vals, ct)
                Dim err = sess.BlockReason()
                If err <> "" Then Return Task.FromResult(DraftResult.Refused(err, "verdict"))
                If sess.AskToCreate(sess.ConfirmSpec()) <> 0 Then
                    Return Task.FromResult(DraftResult.Refused(T(dict, "shell_btn_cancel"), "verdict"))
                End If
                sess.CaptureAndClearPasswords()
                Return Task.FromResult(DraftResult.Applied)
            End Function

        Return New EditorDialog("disk-new-partition",
                                T(dict, "vd_part_title"),
                                {New SettingGroup("new-partition-body", "") With {
                                    .Collapsible = False,
                                    .InitiallyOpen = True,
                                    .Flow = GroupFlow.OneColumn,
                                    .Rows = rows
                                }},
                                saveFn) With {
            .Width = DialogWidth.Wide,
            .Resizable = True,
            .Draft = sess.Draft,
            .SaveCaption = T(dict, "vd_part_btn_create"),
            .Validate = validateFn
        }
    End Function

    Public Function ShowNewPartitionDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String),
                                           doc As VdDisksDoc, takenNames As HashSet(Of String),
                                           ByRef chosenName As String, ByRef cmdArgs As List(Of String),
                                           ByRef credOut As String) As Boolean
        chosenName = ""
        cmdArgs = Nothing
        credOut = ""
        Dim sess As New NewPartitionSession(dict, doc, takenNames)
        Dim spec = BuildNewPartitionDialog(dict, doc, takenNames, ownerHandle, sess)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome IsNot Nothing AndAlso outcome.IsAffirmative Then
            chosenName = sess.ChosenName
            cmdArgs = sess.CommandLine()
            credOut = sess.TakePassword()
            Return cmdArgs IsNot Nothing
        End If
        sess.ClearAllPasswords()
        Return False
    End Function

    Private Function BuildMapsHost(sess As NewPartitionSession) As FrameworkElement
        Dim stack As New StackPanel() With {.Orientation = Orientation.Vertical}
        Dim disks = If(sess.Doc Is Nothing, New List(Of VdDiskInfo)(), sess.Doc.Disks)
        If disks.Count = 0 Then
            stack.Children.Add(New TextBlock() With {.Text = T(sess.Dict, "vd_part_no_disks"), .TextWrapping = TextWrapping.Wrap})
            Return stack
        End If
        For i = 0 To disks.Count - 1
            Dim disk = disks(i)
            Dim bar = sess.Maps(i)
            Dim head As New TextBlock() With {
                .Text = Localization.Format(T(sess.Dict, "vd_part_disk_fmt"), disk.Number, PartitionCommands.ModelOf(disk, sess.Dict),
                                            If(disk.Bus = "", "-", disk.Bus), DiskStates.SizeText(disk.Size),
                                            If(disk.Style = "", "-", disk.Style.ToUpperInvariant())),
                .TextWrapping = TextWrapping.Wrap,
                .Margin = New Thickness(0, 6, 0, 2)
            }
            stack.Children.Add(head)
            If Not disk.Usable Then
                stack.Children.Add(New TextBlock() With {
                    .Text = Localization.Format(T(sess.Dict, "vd_part_disk_refused_fmt"), T(sess.Dict, PartitionCommands.ReasonKey(disk.Reason))),
                    .TextWrapping = TextWrapping.Wrap,
                    .Margin = New Thickness(0, 0, 0, 2)
                })
            End If
            If disk.Warning <> "" Then
                stack.Children.Add(New TextBlock() With {
                    .Text = T(sess.Dict, "vd_part_disk_warning_vhd"),
                    .TextWrapping = TextWrapping.Wrap,
                    .Margin = New Thickness(0, 0, 0, 2)
                })
            End If
            bar.Margin = New Thickness(0, 2, 0, 6)
            stack.Children.Add(bar)
        Next
        If Not disks.Any(Function(x) x.HasUsableFree) Then
            stack.Children.Add(New TextBlock() With {.Text = T(sess.Dict, "vd_part_no_usable"), .TextWrapping = TextWrapping.Wrap})
        End If
        If disks.Count > 3 Then
            Return New ScrollViewer() With {.MaxHeight = 280.0, .VerticalScrollBarVisibility = ScrollBarVisibility.Auto, .Content = stack}
        End If
        Return stack
    End Function

    Private Function BuildPasswordPanel(sess As NewPartitionSession) As FrameworkElement
        Dim panel As New StackPanel() With {.Orientation = Orientation.Vertical}
        Dim pwBox As New PasswordBox() With {.MinWidth = 260.0, .MinHeight = 22.0, .VerticalContentAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 4)}
        AutomationProperties.SetName(pwBox, T(sess.Dict, "shell_lbl_password"))
        Dim pwVisible As New TextBox() With {.MinWidth = 260.0, .MinHeight = 22.0, .VerticalContentAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 4), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetName(pwVisible, T(sess.Dict, "shell_lbl_password"))

        Dim confirmLbl As New TextBlock() With {.Text = T(sess.Dict, "shell_cred_confirm"), .Margin = New Thickness(0, 4, 0, 2)}
        Dim cfBox As New PasswordBox() With {.MinWidth = 260.0, .MinHeight = 22.0, .VerticalContentAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 4)}
        AutomationProperties.SetName(cfBox, T(sess.Dict, "shell_cred_confirm"))
        Dim cfVisible As New TextBox() With {.MinWidth = 260.0, .MinHeight = 22.0, .VerticalContentAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 4), .Visibility = Visibility.Collapsed}
        AutomationProperties.SetName(cfVisible, T(sess.Dict, "shell_cred_confirm"))

        Dim showChk As New CheckBox() With {.Content = T(sess.Dict, "shell_cred_show"), .MinHeight = 22.0, .VerticalContentAlignment = VerticalAlignment.Center, .Margin = New Thickness(0, 2, 0, 4)}

        For Each box In New PasswordBox() {pwBox, cfBox}
            WpfControlKit.ApplyOwnStyle(box, "FileDo.PasswordBox")
        Next
        For Each box In New TextBox() {pwVisible, cfVisible}
            WpfControlKit.ApplyKitStyle(box, "Kit.TextBox")
        Next
        WpfControlKit.ApplyKitStyle(showChk, "Kit.CheckBox")

        Dim syncing = False
        AddHandler pwBox.PasswordChanged, Sub()
                                              If syncing Then Return
                                              syncing = True
                                              sess.Password = pwBox.Password
                                              pwVisible.Text = sess.Password
                                              syncing = False
                                          End Sub
        AddHandler pwVisible.TextChanged, Sub()
                                              If syncing Then Return
                                              syncing = True
                                              sess.Password = pwVisible.Text
                                              pwBox.Password = sess.Password
                                              syncing = False
                                          End Sub
        AddHandler cfBox.PasswordChanged, Sub()
                                              If syncing Then Return
                                              syncing = True
                                              sess.ConfirmPassword = cfBox.Password
                                              cfVisible.Text = sess.ConfirmPassword
                                              syncing = False
                                          End Sub
        AddHandler cfVisible.TextChanged, Sub()
                                              If syncing Then Return
                                              syncing = True
                                              sess.ConfirmPassword = cfVisible.Text
                                              cfBox.Password = sess.ConfirmPassword
                                              syncing = False
                                          End Sub
        AddHandler showChk.Checked, Sub()
                                        pwBox.Visibility = Visibility.Collapsed
                                        pwVisible.Visibility = Visibility.Visible
                                        cfBox.Visibility = Visibility.Collapsed
                                        cfVisible.Visibility = Visibility.Visible
                                    End Sub
        AddHandler showChk.Unchecked, Sub()
                                          pwVisible.Visibility = Visibility.Collapsed
                                          pwBox.Visibility = Visibility.Visible
                                          cfVisible.Visibility = Visibility.Collapsed
                                          cfBox.Visibility = Visibility.Visible
                                      End Sub
        AddHandler panel.Unloaded, Sub()
                                       pwBox.Clear()
                                       cfBox.Clear()
                                       pwVisible.Text = ""
                                       cfVisible.Text = ""
                                   End Sub

        panel.Children.Add(pwBox)
        panel.Children.Add(pwVisible)
        panel.Children.Add(confirmLbl)
        panel.Children.Add(cfBox)
        panel.Children.Add(cfVisible)
        panel.Children.Add(showChk)
        Return panel
    End Function

    ' ---- DiskDestroyPartitionDialog (exact typed name, Cancel default) ----

    Public Function MatchesDestroyName(expectedName As String, typed As String) As Boolean
        Dim exp = If(expectedName, "")
        Return exp <> "" AndAlso String.Equals(If(typed, "").Trim(), exp, StringComparison.Ordinal)
    End Function

    Public Function BuildDestroyPartitionDialog(dict As Dictionary(Of String, String),
                                                expectedName As String, place As String) As EditorDialog
        Dim draft As New DraftValues()
        draft.SetValue("confirm-name", "")
        draft.SetValue("wipe", False)

        Dim intro = Localization.Format(TM(dict, "vd_part_destroy_fmt"),
                                        expectedName, If(String.IsNullOrEmpty(place), expectedName, place))
        Dim nameBox As New TextSetting("confirm-name", T(dict, "vd_part_destroy_lbl")) With {
            .LtrValue = True,
            .Read = Function() "",
            .Write = Sub(v)
                     End Sub,
            .Validate = Function(v)
                            If Not MatchesDestroyName(expectedName, v) Then Return T(dict, "vd_part_destroy_lbl")
                            Return Nothing
                        End Function
        }
        Dim wipeCheck As New BoolSetting("wipe", T(dict, "vd_part_destroy_wipe")) With {
            .Read = Function() False,
            .Write = Sub(v)
                     End Sub
        }
        Dim validateFn As Func(Of DraftValues, DraftResult) =
            Function(vals)
                If Not MatchesDestroyName(expectedName, vals.[Get](Of String)("confirm-name")) Then
                    Return DraftResult.Refused(T(dict, "vd_part_destroy_lbl"), "confirm-name")
                End If
                Return DraftResult.Applied
            End Function

        Return DiskSmallDialogs.CreateSmallEditor("disk-destroy-partition",
                                                  T(dict, "vd_part_destroy_title"),
                                                  intro,
                                                  {nameBox, wipeCheck},
                                                  T(dict, "vd_part_btn_delete"),
                                                  Function(vals, ct) Task.FromResult(validateFn(vals)),
                                                  validateFn:=validateFn,
                                                  draft:=draft,
                                                  initialFocus:="confirm-name",
                                                  destructiveSafeDefault:=True)
    End Function

    Public Function ShowDestroyPartitionDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String),
                                               expectedName As String, place As String, ByRef wipeOut As Boolean) As Boolean
        wipeOut = False
        Dim spec = BuildDestroyPartitionDialog(dict, expectedName, place)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative Then Return False
        If Not MatchesDestroyName(expectedName, outcome.Values?.[Get](Of String)("confirm-name")) Then Return False
        wipeOut = outcome.Values IsNot Nothing AndAlso outcome.Values.[Get](Of Boolean)("wipe")
        Return True
    End Function

    ' ---- DiskAdoptDialog ----

    Public Function BuildAdoptDialog(dict As Dictionary(Of String, String),
                                     candidates As List(Of KeyValuePair(Of VdDiskInfo, VdPartInfo)),
                                     takenNames As HashSet(Of String)) As EditorDialog
        Dim found = If(candidates, New List(Of KeyValuePair(Of VdDiskInfo, VdPartInfo))())
        Dim taken = If(takenNames, New HashSet(Of String)(StringComparer.OrdinalIgnoreCase))
        Dim defaultGuid = If(found.Count > 0, found(0).Value.Guid, "")
        Dim proposal = DiskSmallDialogs.SuggestDiskName("partition-disk", taken)

        Dim draft As New DraftValues()
        draft.SetValue("candidate", defaultGuid)
        draft.SetValue("name", proposal)

        Dim candSetting As New ChoiceSetting("candidate", T(dict, "vd_part_adopt_lbl")) With {
            .Style = ChoiceStyle.DropDown,
            .Choices = Function()
                           Dim list As New List(Of ChoiceItem)(found.Count)
                           For Each kv In found
                               Dim label = Localization.Format(T(dict, "vd_part_adopt_item_fmt"),
                                                               kv.Key.Number, PartitionCommands.ModelOf(kv.Key, dict),
                                                               DiskStates.SizeText(kv.Value.Length),
                                                               PartitionCommands.OffsetText(kv.Value.Offset))
                               list.Add(New ChoiceItem(kv.Value.Guid, label))
                           Next
                           Return list.ToArray()
                       End Function,
            .Read = Function() defaultGuid,
            .Write = Sub(v)
                     End Sub
        }
        Dim nameSetting As New TextSetting("name", T(dict, "vd_mgr_add_name")) With {
            .MaxLength = 40,
            .LtrValue = True,
            .Read = Function() proposal,
            .Write = Sub(v)
                     End Sub
        }
        Dim statusSetting As New InfoSetting("verdict", "") With {
            .Value = Function()
                         Dim chosen = If(draft.IsChanged("candidate"), draft.[Get](Of String)("candidate"), defaultGuid)
                         If String.IsNullOrEmpty(chosen) Then Return T(dict, "vd_part_adopt_none")
                         Dim current = If(draft.IsChanged("name"), draft.[Get](Of String)("name"), proposal)
                         Dim err = DiskSmallDialogs.ValidateDiskName(dict, current, taken)
                         Return If(err = "", T(dict, "vd_mgr_add_name_ok"), err)
                     End Function
        }
        Dim validateFn As Func(Of DraftValues, DraftResult) =
            Function(vals)
                Dim chosen = If(vals.[Get](Of String)("candidate"), "")
                If String.IsNullOrEmpty(chosen) Then Return DraftResult.Refused(T(dict, "vd_part_adopt_none"), "candidate")
                Dim err = DiskSmallDialogs.ValidateDiskName(dict, vals.[Get](Of String)("name"), taken)
                Return If(err = "", DraftResult.Applied, DraftResult.Refused(err, "name"))
            End Function

        Return DiskSmallDialogs.CreateSmallEditor("disk-adopt",
                                                  T(dict, "vd_part_adopt_title"),
                                                  TM(dict, "vd_part_adopt_text"),
                                                  {candSetting, nameSetting, statusSetting},
                                                  T(dict, "vd_part_btn_adopt"),
                                                  Function(vals, ct) Task.FromResult(validateFn(vals)),
                                                  validateFn:=validateFn,
                                                  draft:=draft,
                                                  initialFocus:="name")
    End Function

    Public Function ShowAdoptDialog(ownerHandle As IntPtr, dict As Dictionary(Of String, String),
                                    candidates As List(Of KeyValuePair(Of VdDiskInfo, VdPartInfo)),
                                    takenNames As HashSet(Of String),
                                    ByRef chosenGuid As String, ByRef chosenName As String) As Boolean
        chosenGuid = ""
        chosenName = ""
        Dim spec = BuildAdoptDialog(dict, candidates, takenNames)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing OrElse Not outcome.IsAffirmative OrElse outcome.Values Is Nothing Then Return False
        chosenGuid = If(outcome.Values.[Get](Of String)("candidate"), "")
        chosenName = If(outcome.Values.[Get](Of String)("name"), "").Trim()
        Return chosenGuid <> "" AndAlso chosenName <> ""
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
