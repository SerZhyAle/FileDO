Imports System.IO

' The "Send logs" flow (DIAGNOSTIC-REPORT 0.16), one copy for every place that offers it: the About
' page, and the Send logs button of every problem dialog.
'
' Order matters here:
'   1. Available logs are counted first; when there are none the user is told so without building an
'      archive (APP-BEHAVIOUR rule 5).
'   2. A sanitized temporary archive is built and shown in LogArchiveReviewDialog before any mail
'      client, clipboard copy or Explorer window opens (DIAGNOSTIC-REPORT 0.16 invariant 1).
'   3. Above the mail-attachment ceiling, Send is disabled with a clear notice while Open archive and
'      Save copy.. stay available (invariant 2).
'   4. Pressing Send tries a Simple MAPI composer modal to the host window first, then falls back to
'      clipboard file copy + Explorer reveal + mailto: only when a mail handler is registered,
'      printing the full archive path when none exists (invariant 3).
'   5. Cancelling the review or aborting the Simple MAPI composer deletes the temporary archive
'      immediately (invariant 4).
Module LogSender

    Public Sub Run(owner As IWin32Window)
        Dim title = Localization.T("logs_title")

        If LogReport.CountAvailable() = 0 Then
            ShellDialog.Notice(owner, title, Localization.T("logs_none"))
            Return
        End If

        Dim pkg As LogArchivePackage = Nothing
        Dim busy = TryCast(owner, Control)
        Try
            If busy IsNot Nothing Then busy.Cursor = Cursors.WaitCursor
            pkg = LogReport.BuildArchivePackage(ShellSettings.Language())
        Catch ex As Exception
            ShellLog.Write("send logs: building the archive", ex)
            If busy IsNot Nothing Then busy.Cursor = Cursors.Default
            If ShellDialog.Problem(owner, Localization.Format(Localization.T("logs_error"), Problems.Cause(ex)),
                                   Localization.T("shell_btn_retry"), offerLogs:=False,
                                   actionGlyph:=GlyphRef.Vocabulary("action.retry")) Then
                Run(owner)
            End If
            Return
        Finally
            If busy IsNot Nothing Then busy.Cursor = Cursors.Default
        End Try

        If pkg Is Nothing OrElse String.IsNullOrEmpty(pkg.ArchivePath) Then
            ShellDialog.Notice(owner, title, Localization.T("logs_none"))
            Return
        End If

        Dim confirmed As Boolean = False
        Dim dict = Localization.GetDict(ShellSettings.Language())
        Using review As New LogArchiveReviewDialog(pkg, dict, busy)
            If owner Is Nothing Then review.StartPosition = FormStartPosition.CenterScreen
            confirmed = (review.ShowDialog(owner) = DialogResult.OK) AndAlso Not pkg.OverAttachmentCeiling
        End Using

        If Not confirmed Then
            LogReport.DiscardArchive(pkg.ArchivePath)
            Return
        End If

        Dim ownerForm As Form = TryCast(owner, Form)
        If ownerForm Is Nothing AndAlso busy IsNot Nothing Then ownerForm = busy.FindForm()
        Dim ownerHandle As IntPtr = IntPtr.Zero
        If owner IsNot Nothing Then
            Try
                ownerHandle = owner.Handle
            Catch
                ownerHandle = IntPtr.Zero
            End Try
        End If

        Dim wasTopMost As Boolean = (ownerForm IsNot Nothing AndAlso ownerForm.TopMost)
        Dim nativeOutcome As NativeMailOutcome = NativeMailOutcome.Unavailable
        If wasTopMost Then ownerForm.TopMost = False
        Try
            nativeOutcome = LogReport.SendViaSimpleMapi(
                LogReport.AuthorEmail,
                pkg.ArchivePath,
                LogReport.MailSubject(),
                LogReport.MapiMailBody(),
                ownerHandle)
        Finally
            If wasTopMost AndAlso ownerForm IsNot Nothing AndAlso Not ownerForm.IsDisposed Then
                ownerForm.TopMost = True
            End If
        End Try

        Dim handlerPresent As Boolean = (nativeOutcome = NativeMailOutcome.Unavailable) AndAlso LogReport.HasMailHandler()
        Dim nextStep As DiagnosticHandoffAction = LogReport.DecideAfterReview(True, nativeOutcome, handlerPresent)

        Select Case nextStep
            Case DiagnosticHandoffAction.Completed
                Return

            Case DiagnosticHandoffAction.DiscardedOnCancel
                LogReport.DiscardArchive(pkg.ArchivePath)
                Return

            Case DiagnosticHandoffAction.FallbackWithMailto, DiagnosticHandoffAction.FallbackPathOnly
                Dim failedSteps As New List(Of String)()
                LogReport.CopyArchiveToClipboard(pkg.ArchivePath, failedSteps)
                LogReport.RevealInExplorer(pkg.ArchivePath, failedSteps)

                Dim msg As String
                If nextStep = DiagnosticHandoffAction.FallbackWithMailto Then
                    LogReport.OpenMailClient(pkg.ArchivePath, failedSteps)
                    msg = Localization.Format(Localization.T("logs_ready"), pkg.ArchivePath, pkg.IncludedLogCount)
                Else
                    ShellLog.Info("send logs: no mail handler registered; skipped mailto")
                    msg = Localization.Format(Localization.T("logs_no_mail_handler"), pkg.ArchivePath, pkg.IncludedLogCount)
                End If

                If failedSteps.Count > 0 Then
                    msg &= Environment.NewLine & Environment.NewLine & Localization.T("logs_partial")
                    For Each key In failedSteps
                        msg &= Environment.NewLine & Localization.T(key)
                    Next
                End If
                ShellDialog.Notice(owner, title, msg)
        End Select
    End Sub

End Module

' Pre-send review of the already-redacted diagnostic archive before any mail client or fallback
' handoff opens (DIAGNOSTIC-REPORT 0.16 invariants 1 and 2, BUTTONS 2.0 section 4 rule 4).
Public Class LogArchiveReviewDialog
    Inherits Form

    Private ReadOnly package As LogArchivePackage
    Private ReadOnly dict As Dictionary(Of String, String)
    Private ReadOnly scaleOwner As Control

    Private ReadOnly summaryLabel As Label
    Private ReadOnly overCeilingLabel As Label
    Private ReadOnly entriesHeaderLabel As Label
    Private ReadOnly entriesList As ListBox
    Private ReadOnly previewHeaderLabel As Label
    Private ReadOnly previewBox As TextBox
    Private ReadOnly privacyLabel As Label
    Private ReadOnly openBtn As GlyphButton
    Private ReadOnly saveBtn As GlyphButton
    Private ReadOnly cancelBtn As GlyphButton
    Private ReadOnly sendBtn As GlyphButton
    Private ReadOnly entryRows As New List(Of ReviewEntryItem)()

    Private NotInheritable Class ReviewEntryItem
        Public ReadOnly Entry As LogArchiveEntryInfo
        Public ReadOnly LabelText As String

        Public Sub New(entryInfo As LogArchiveEntryInfo, display As String)
            Entry = entryInfo
            LabelText = display
        End Sub

        Public Overrides Function ToString() As String
            Return LabelText
        End Function
    End Class

    Friend Sub New(pkg As LogArchivePackage, languageDict As Dictionary(Of String, String), ownerControl As Control)
        package = If(pkg, New LogArchivePackage())
        dict = If(languageDict, Localization.GetDict("en"))
        scaleOwner = ownerControl

        SuspendLayout()
        Me.Text = T("logs_title")
        FormBorderStyle = FormBorderStyle.Sizable
        MinimizeBox = False
        MaximizeBox = True
        ShowInTaskbar = False
        ShowIcon = False
        KeyPreview = True
        StartPosition = FormStartPosition.CenterParent
        AutoScaleMode = AutoScaleMode.Font
        Font = Theme.FontBody()
        MinimumSize = Ui.PxSize(ScaleRef(), 560, 440)
        ClientSize = Ui.PxSize(ScaleRef(), 660, 520)

        Dim root As New TableLayoutPanel With {
            .Dock = DockStyle.Fill,
            .ColumnCount = 1,
            .RowCount = 8,
            .Padding = PPad(18, 16, 18, 14),
            .Margin = New Padding(0)
        }
        root.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 100.0F))
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        root.RowStyles.Add(New RowStyle(SizeType.Absolute, P(116)))
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        root.RowStyles.Add(New RowStyle(SizeType.Percent, 100.0F))
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))
        root.RowStyles.Add(New RowStyle(SizeType.AutoSize))

        summaryLabel = New Label With {
            .Text = Localization.Format(T("logs_review_summary_fmt"), package.FileName, LogReport.FormatByteSize(package.ByteSize)),
            .UseMnemonic = False,
            .AutoSize = True,
            .Margin = PPad(0, 0, 0, 6)
        }

        overCeilingLabel = New Label With {
            .Text = Localization.Format(TM("logs_review_over_ceiling_fmt"), LogReport.FormatByteSize(package.AttachmentCeilingBytes)),
            .UseMnemonic = False,
            .AutoSize = True,
            .Visible = package.OverAttachmentCeiling,
            .Margin = PPad(0, 0, 0, 8)
        }

        entriesHeaderLabel = New Label With {
            .Text = T("logs_review_entries_lbl"),
            .UseMnemonic = False,
            .AutoSize = True,
            .Margin = PPad(0, 2, 0, 4)
        }

        entriesList = New ListBox With {
            .Dock = DockStyle.Fill,
            .IntegralHeight = False,
            .BorderStyle = BorderStyle.FixedSingle,
            .AccessibleName = T("logs_review_entries_lbl"),
            .Margin = PPad(0, 0, 0, 8)
        }

        For Each item As LogArchiveEntryInfo In package.Entries
            Dim row As New ReviewEntryItem(item, FormatEntryRow(item))
            entryRows.Add(row)
            entriesList.Items.Add(row)
        Next
        AddHandler entriesList.SelectedIndexChanged, AddressOf EntriesList_SelectedIndexChanged

        previewHeaderLabel = New Label With {
            .Text = T("logs_review_preview_lbl"),
            .UseMnemonic = False,
            .AutoSize = True,
            .Margin = PPad(0, 2, 0, 4)
        }

        previewBox = New TextBox With {
            .Dock = DockStyle.Fill,
            .Multiline = True,
            .ReadOnly = True,
            .WordWrap = False,
            .ScrollBars = ScrollBars.Both,
            .BorderStyle = BorderStyle.FixedSingle,
            .AccessibleName = T("logs_review_preview_lbl"),
            .Margin = PPad(0, 0, 0, 8)
        }

        privacyLabel = New Label With {
            .Text = TM("logs_review_privacy"),
            .UseMnemonic = False,
            .AutoSize = True,
            .Margin = PPad(0, 2, 0, 10)
        }

        Dim bar As New TableLayoutPanel With {
            .Dock = DockStyle.Fill,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .ColumnCount = 2,
            .RowCount = 1,
            .Margin = New Padding(0)
        }
        bar.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 50.0F))
        bar.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 50.0F))
        bar.RowStyles.Add(New RowStyle(SizeType.AutoSize))

        Dim gap As Integer = P(UiTokens.ButtonGap())

        Dim inspectRow As New FlowLayoutPanel With {
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .FlowDirection = FlowDirection.LeftToRight,
            .WrapContents = True,
            .Anchor = AnchorStyles.Left Or AnchorStyles.Bottom,
            .Margin = New Padding(0)
        }

        openBtn = New GlyphButton With {
            .Text = T("logs_review_btn_open"),
            .AccessibleName = T("logs_review_btn_open"),
            .Glyph = GlyphRef.Vocabulary("content.folder"),
            .Tier = 16,
            .Face = GlyphButtonFace.Normal,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .Margin = New Padding(0, gap, gap, 0)
        }
        AddHandler openBtn.Click, AddressOf OpenArchive_Click

        saveBtn = New GlyphButton With {
            .Text = T("logs_review_btn_save"),
            .AccessibleName = T("logs_review_btn_save"),
            .Glyph = GlyphRef.Vocabulary("action.save"),
            .Tier = 16,
            .Face = GlyphButtonFace.Normal,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .Margin = New Padding(0, gap, 0, 0)
        }
        AddHandler saveBtn.Click, AddressOf SaveCopy_Click

        inspectRow.Controls.Add(openBtn)
        inspectRow.Controls.Add(saveBtn)
        AddHandler inspectRow.SizeChanged, Sub() Ui.EqualizeRowHeights(inspectRow)

        ' BUTTONS 2.0 section 4 rule 4: Cancel precedes the final affirmative Send button.
        Dim answerRow As New FlowLayoutPanel With {
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .FlowDirection = FlowDirection.LeftToRight,
            .WrapContents = True,
            .Anchor = AnchorStyles.Right Or AnchorStyles.Bottom,
            .Margin = New Padding(0)
        }

        cancelBtn = New GlyphButton With {
            .Text = T("shell_btn_cancel"),
            .AccessibleName = T("shell_btn_cancel"),
            .Glyph = GlyphRef.Vocabulary("action.cancel"),
            .Tier = 16,
            .Face = GlyphButtonFace.Normal,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .Margin = New Padding(gap, gap, 0, 0),
            .DialogResult = DialogResult.Cancel
        }

        sendBtn = New GlyphButton With {
            .Text = T("logs_review_btn_send"),
            .AccessibleName = T("logs_review_btn_send"),
            .Glyph = GlyphRef.Vocabulary("action.email"),
            .Tier = 16,
            .Face = If(package.OverAttachmentCeiling, GlyphButtonFace.Normal, GlyphButtonFace.AnswerOk),
            .Enabled = Not package.OverAttachmentCeiling,
            .AutoSize = True,
            .AutoSizeMode = AutoSizeMode.GrowAndShrink,
            .Margin = New Padding(gap, gap, 0, 0)
        }
        AddHandler sendBtn.Click, AddressOf Send_Click

        answerRow.Controls.Add(cancelBtn)
        answerRow.Controls.Add(sendBtn)
        AddHandler answerRow.SizeChanged, Sub() Ui.EqualizeRowHeights(answerRow)

        bar.Controls.Add(inspectRow, 0, 0)
        bar.Controls.Add(answerRow, 1, 0)

        root.Controls.Add(summaryLabel, 0, 0)
        root.Controls.Add(overCeilingLabel, 0, 1)
        root.Controls.Add(entriesHeaderLabel, 0, 2)
        root.Controls.Add(entriesList, 0, 3)
        root.Controls.Add(previewHeaderLabel, 0, 4)
        root.Controls.Add(previewBox, 0, 5)
        root.Controls.Add(privacyLabel, 0, 6)
        root.Controls.Add(bar, 0, 7)
        Controls.Add(root)

        Ui.Wrap(summaryLabel, root, P(36))
        Ui.Wrap(overCeilingLabel, root, P(36))
        Ui.Wrap(privacyLabel, root, P(36))

        CancelButton = cancelBtn
        If Not package.OverAttachmentCeiling Then
            AcceptButton = sendBtn
            ActiveControl = sendBtn
        Else
            ActiveControl = openBtn
        End If

        If entriesList.Items.Count > 0 Then
            entriesList.SelectedIndex = 0
        End If

        ApplyTheme()
        Theme.Watch(Me, AddressOf ApplyTheme)
        ResumeLayout(True)
    End Sub

    Private Function ScaleRef() As Control
        Return If(scaleOwner, CType(Me, Control))
    End Function

    Private Function P(designPixels As Integer) As Integer
        Return Ui.Px(ScaleRef(), designPixels)
    End Function

    Private Function PPad(l As Integer, t As Integer, r As Integer, b As Integer) As Padding
        Return Ui.PxPad(ScaleRef(), l, t, r, b)
    End Function

    Private Function T(key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return v
        Return Localization.T(key)
    End Function

    Private Function TM(key As String) As String
        Return Localization.Multiline(T(key))
    End Function

    Private Function FormatEntryRow(entryInfo As LogArchiveEntryInfo) As String
        Dim statusText As String
        Select Case entryInfo.Status
            Case LogArchiveEntryStatus.Truncated
                statusText = T("logs_review_status_truncated")
            Case LogArchiveEntryStatus.Omitted
                statusText = T("logs_review_status_omitted")
            Case LogArchiveEntryStatus.Unreadable
                statusText = T("logs_review_status_unreadable")
            Case Else
                statusText = T("logs_review_status_included")
        End Select
        Return entryInfo.Name & " - " & LogReport.FormatByteSize(entryInfo.UncompressedBytes) & " - " & statusText
    End Function

    Private Sub EntriesList_SelectedIndexChanged(sender As Object, e As EventArgs)
        Dim selected As ReviewEntryItem = TryCast(entriesList.SelectedItem, ReviewEntryItem)
        If selected Is Nothing Then
            previewBox.Text = ""
            Return
        End If
        If Not selected.Entry.InZip OrElse selected.Entry.Status = LogArchiveEntryStatus.Unreadable Then
            previewBox.Text = T("logs_review_preview_unavailable")
            previewBox.SelectionStart = 0
            previewBox.SelectionLength = 0
            Return
        End If
        Try
            Dim wasTruncated As Boolean = False
            Dim content As String = LogReport.ReadEntryPreview(package.ArchivePath, selected.Entry.Name, wasTruncated)
            If wasTruncated Then
                content &= Environment.NewLine & Environment.NewLine &
                    Localization.Format(T("logs_review_preview_truncated_fmt"),
                                        LogReport.MaxPreviewChars.ToString(System.Globalization.CultureInfo.InvariantCulture))
            End If
            previewBox.Text = content
            previewBox.SelectionStart = 0
            previewBox.SelectionLength = 0
        Catch ex As Exception
            ShellLog.Write("send logs: preview entry " & selected.Entry.Name, ex)
            previewBox.Text = T("logs_review_preview_unavailable")
        End Try
    End Sub

    Private Sub OpenArchive_Click(sender As Object, e As EventArgs)
        If Not LogReport.OpenArchiveFile(package.ArchivePath) Then
            ShellDialog.Notice(Me, T("logs_title"),
                               Localization.Format(TM("logs_review_open_failed_fmt"),
                                                   package.ArchivePath,
                                                   T("logs_problem_explorer")))
        End If
    End Sub

    Private Sub SaveCopy_Click(sender As Object, e As EventArgs)
        Dim targetPath As String = ""
        Using dlg As New SaveFileDialog()
            dlg.Title = T("logs_review_btn_save")
            dlg.FileName = package.FileName
            dlg.DefaultExt = "zip"
            dlg.Filter = T("logs_review_save_filter") & "|*.zip"
            If dlg.ShowDialog(Me) <> DialogResult.OK Then Return
            targetPath = dlg.FileName
        End Using
        If String.IsNullOrWhiteSpace(targetPath) Then Return
        Try
            File.Copy(package.ArchivePath, targetPath, overwrite:=True)
        Catch ex As Exception
            ShellLog.Write("send logs: save archive copy", ex)
            If ShellDialog.Problem(Me,
                                   Localization.Format(TM("logs_review_save_failed_fmt"), targetPath, Problems.Cause(ex)),
                                   T("shell_btn_retry"),
                                   offerLogs:=False,
                                   actionGlyph:=GlyphRef.Vocabulary("action.retry")) Then
                SaveCopy_Click(sender, e)
            End If
        End Try
    End Sub

    Private Sub Send_Click(sender As Object, e As EventArgs)
        If package.OverAttachmentCeiling Then Return
        DialogResult = DialogResult.OK
        Close()
    End Sub

    Protected Overrides Sub OnHandleCreated(e As EventArgs)
        MyBase.OnHandleCreated(e)
        Chrome.Apply(Me)
    End Sub

    Private Sub ApplyTheme()
        Ui.SuspendTree(Me)
        Try
            Dim p = Theme.Current
            BackColor = p.Surface
            ForeColor = p.Text
            Ui.HitTargetFloor(Me)

            summaryLabel.Font = Theme.FontBodyStrong()
            summaryLabel.ForeColor = p.Text

            overCeilingLabel.Font = Theme.FontBodyStrong()
            overCeilingLabel.ForeColor = p.Warning

            entriesHeaderLabel.Font = Theme.FontBody()
            entriesHeaderLabel.ForeColor = p.Text

            entriesList.Font = Theme.FontBody()
            entriesList.BackColor = p.SurfaceAlt
            entriesList.ForeColor = p.Text

            previewHeaderLabel.Font = Theme.FontBody()
            previewHeaderLabel.ForeColor = p.Text

            previewBox.Font = Theme.FontMono()
            previewBox.BackColor = p.SurfaceAlt
            previewBox.ForeColor = p.Text

            privacyLabel.Font = Theme.FontCaption()
            privacyLabel.ForeColor = p.MutedText

            openBtn.Font = Theme.FontBody()
            saveBtn.Font = Theme.FontBody()
            cancelBtn.Font = Theme.FontBody()
            sendBtn.Font = If(package.OverAttachmentCeiling, Theme.FontBody(), Theme.FontBodyStrong())
            sendBtn.Face = If(package.OverAttachmentCeiling, GlyphButtonFace.Normal, GlyphButtonFace.AnswerOk)
        Finally
            Ui.ResumeTree(Me)
        End Try
    End Sub

    ' ---- test inspection seams (never shown) ------------------------------

    Friend ReadOnly Property SendEnabledForTest As Boolean
        Get
            Return sendBtn.Enabled
        End Get
    End Property

    Friend ReadOnly Property OpenEnabledForTest As Boolean
        Get
            Return openBtn.Enabled
        End Get
    End Property

    Friend ReadOnly Property SaveEnabledForTest As Boolean
        Get
            Return saveBtn.Enabled
        End Get
    End Property

    Friend ReadOnly Property OverCeilingVisibleForTest As Boolean
        Get
            ' Control.Visible returns False while the parent Form has not been shown; read STATE_VISIBLE (2) directly.
            Dim m = GetType(Control).GetMethod("GetState", Reflection.BindingFlags.Instance Or Reflection.BindingFlags.NonPublic)
            If m IsNot Nothing Then Return CBool(m.Invoke(overCeilingLabel, New Object() {2}))
            Return overCeilingLabel.Visible
        End Get
    End Property

    Friend ReadOnly Property SummaryTextForTest As String
        Get
            Return summaryLabel.Text
        End Get
    End Property

    Friend ReadOnly Property PreviewTextForTest As String
        Get
            Return previewBox.Text
        End Get
    End Property

    Friend ReadOnly Property EntryTextsForTest As String()
        Get
            Return entryRows.Select(Function(r) r.LabelText).ToArray()
        End Get
    End Property

    Friend Sub SelectEntryForTest(index As Integer)
        If index >= 0 AndAlso index < entriesList.Items.Count Then
            entriesList.SelectedIndex = index
        End If
    End Sub

End Class
