' Local help mode for a BooleanOption (BOOLEAN-OPTION 2.3 section 4):
' Summary is shown on pointer hover or keyboard focus; Persistent on click/activation.
Public Enum OptionHelpMode
    None = 0
    Summary = 1
    Persistent = 2
End Enum

' Single authored source for an option's local help (BOOLEAN-OPTION 2.3 section 4.2):
' summary (hover/focus) and full explanation (activated) resolve from one source so they never contradict.
Public NotInheritable Class OptionHelpSource
    Public ReadOnly PageId As String
    Public ReadOnly ElementId As String
    Public ReadOnly SummaryKey As String
    Public ReadOnly FullKey As String
    Public ReadOnly UndoKey As String
    Private ReadOnly literalSummary As String
    Private ReadOnly literalFull As String

    Private Sub New(pageId As String, elementId As String, summaryKey As String, fullKey As String, undoKey As String,
                    literalSummary As String, literalFull As String)
        Me.PageId = If(pageId, "")
        Me.ElementId = If(elementId, "")
        Me.SummaryKey = If(summaryKey, "")
        Me.FullKey = If(fullKey, "")
        Me.UndoKey = If(undoKey, "")
        Me.literalSummary = If(literalSummary, "")
        Me.literalFull = If(literalFull, "")
    End Sub

    Public Shared Function FromHelpElement(pageId As String, elementId As String) As OptionHelpSource
        Dim page = HelpContent.PageById(pageId)
        If page Is Nothing Then Return Nothing
        Dim el = page.ElementById(elementId)
        If el Is Nothing Then Return Nothing
        Return New OptionHelpSource(pageId, elementId, el.OneKey, el.FullKey, el.UndoKey, "", "")
    End Function

    Public Shared Function FromKeys(summaryKey As String, fullKey As String, Optional undoKey As String = "") As OptionHelpSource
        Return New OptionHelpSource("", "", summaryKey, fullKey, undoKey, "", "")
    End Function

    Public Shared Function FromText(fullText As String, Optional summaryText As String = "") As OptionHelpSource
        Dim full = If(fullText, "").Trim()
        Dim sum = If(summaryText, "").Trim()
        If sum = "" Then sum = FirstSentenceOf(full)
        Return New OptionHelpSource("", "", "", "", "", sum, full)
    End Function

    Public Function Summary(Optional dict As Dictionary(Of String, String) = Nothing) As String
        If SummaryKey <> "" Then Return Resolve(SummaryKey, dict)
        If literalSummary <> "" Then Return literalSummary
        Return FirstSentenceOf(FullText(dict))
    End Function

    Public Function FullText(Optional dict As Dictionary(Of String, String) = Nothing) As String
        If FullKey <> "" Then
            Dim body = Resolve(FullKey, dict)
            If UndoKey <> "" Then
                Dim undo = Resolve(UndoKey, dict)
                If undo <> "" Then body &= Environment.NewLine & Environment.NewLine & undo
            End If
            Return body
        End If
        If literalFull <> "" Then Return literalFull
        Return Summary(dict)
    End Function

    Private Shared Function Resolve(key As String, dict As Dictionary(Of String, String)) As String
        If dict IsNot Nothing Then
            Dim v As String = Nothing
            If dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        End If
        Return Localization.T(key)
    End Function

    Friend Shared Function FirstSentenceOf(text As String) As String
        If String.IsNullOrWhiteSpace(text) Then Return ""
        Dim trimmed = text.Trim()
        Dim idx = trimmed.IndexOfAny(New Char() {"."c, "!"c, "?"c})
        If idx >= 0 AndAlso idx < trimmed.Length - 1 Then Return trimmed.Substring(0, idx + 1).Trim()
        Return trimmed
    End Function
End Class

' A boolean option (BOOLEAN-OPTION 2.3): a visible square checkbox at the reading start, then one text
' cell - a heading row (the meaning's vocabulary glyph when one is set, the short name, and an optional
' app.help button) and, when one is useful, an explanation under it in the next smaller text role. It is
' a CheckBox, so every caller keeps Checked, CheckedChanged, the keyboard and the one named checkbox
' screen readers already know; only the drawing, optional local help and the places a pointer click
' toggles it are this class's own.
'
' Section 2: an 8-unit gap from the box to the cell, 4 from the heading to the explanation, 8 between the
' glyph, the name and the optional help button; the box is the UiTokens.OptionBox square (20 pointer) on
' the first heading line, not centred on a long explanation; the row is its content's height and never
' less than the ordinary target. The explanation and a long caption wrap inside the width a layout gives
' (MaximumSize) and are never cut.
' Section 3.1: a click on the box, the glyph or the caption toggles once; the explanation, the empty space
' after the heading, the help button and the background do not. Space toggles a focused option; a
' disabled one toggles from no path and shows why (DisabledReason) under its heading. The check is vector
' geometry drawn in the palette's roles - never baked black or white - so a theme switch is a repaint.
Public Class BooleanOption
    Inherits CheckBox

    Private explanationValue As String = ""
    Private disabledReasonValue As String = ""
    Private glyphValue As GlyphRef = Nothing
    Private helpSourceValue As OptionHelpSource = Nothing
    Private helpButtonControl As GlyphButton = Nothing
    Private hot As Boolean = False
    Private pressedOnHeading As Boolean = False
    Private noteFontValue As Font = Nothing
    Private noteFontDpi As Integer = 0
    Private popup As _OptionHelpPopup = Nothing
    Private activeModeValue As OptionHelpMode = OptionHelpMode.None
    Private activeTextValue As String = ""
    Private activePopupBoundsValue As Rectangle = Rectangle.Empty
    Private activeHasCloseValue As Boolean = False
    Private hoverCloseTimer As Timer = Nothing
    Private messageFilter As EscapeAndOutsideFilter = Nothing
    Private suppressFocusSummary As Boolean = False
    Private suppressHoverUntilLeave As Boolean = False
    Private suppressNextHelpClick As Boolean = False
    Private pointerInPopup As Boolean = False
    Private pointerInHelpButton As Boolean = False

    Public Sub New()
        SetStyle(ControlStyles.UserPaint Or ControlStyles.AllPaintingInWmPaint Or
                 ControlStyles.OptimizedDoubleBuffer Or ControlStyles.ResizeRedraw, True)
        AutoSize = True
        TabStop = True
    End Sub

    ' What enabling or disabling it does, when the caption does not make that clear (section 2.3). Empty
    ' when the option is obvious: no second row is reserved then. It is the checkbox's accessible
    ' description unless the caller set another.
    Public Property Explanation As String
        Get
            Return explanationValue
        End Get
        Set(value As String)
            Dim previous = explanationValue
            explanationValue = If(value, "")
            If String.IsNullOrEmpty(AccessibleDescription) OrElse AccessibleDescription = previous Then
                AccessibleDescription = If(explanationValue = "", Nothing, explanationValue)
            End If
            Relayout()
        End Set
    End Property

    ' Why the option cannot be changed now and what would allow it (section 3.5), shown under the
    ' heading while the option is disabled.
    Public Property DisabledReason As String
        Get
            Return disabledReasonValue
        End Get
        Set(value As String)
            disabledReasonValue = If(value, "")
            Relayout()
        End Set
    End Property

    ' The option's meaning, drawn before the name at the caption glyph tier, or Nothing.
    Public Property Glyph As GlyphRef
        Get
            Return glyphValue
        End Get
        Set(value As GlyphRef)
            glyphValue = value
            Relayout()
        End Set
    End Property

    ' Single authored source for local option help (BOOLEAN-OPTION 2.3 section 4).
    ' When Nothing, no ? button is created and no horizontal or vertical space is reserved.
    Public Property HelpSource As OptionHelpSource
        Get
            Return helpSourceValue
        End Get
        Set(value As OptionHelpSource)
            helpSourceValue = value
            If helpSourceValue IsNot Nothing Then
                EnsureHelpButton()
                RefreshHelpText()
            Else
                DismissHelp(False)
                RemoveHelpButton()
            End If
            Relayout()
        End Set
    End Property

    Public ReadOnly Property HasHelp As Boolean
        Get
            Return helpSourceValue IsNot Nothing
        End Get
    End Property

    Friend ReadOnly Property HelpButton As GlyphButton
        Get
            Return helpButtonControl
        End Get
    End Property

    Friend ReadOnly Property ActiveHelpMode As OptionHelpMode
        Get
            Return activeModeValue
        End Get
    End Property

    Friend ReadOnly Property ActiveHelpText As String
        Get
            Return activeTextValue
        End Get
    End Property

    Friend ReadOnly Property ActiveHelpPopupBounds As Rectangle
        Get
            Return activePopupBoundsValue
        End Get
    End Property

    Friend ReadOnly Property ActiveHelpIsModal As Boolean
        Get
            Return False
        End Get
    End Property

    Friend ReadOnly Property ActiveHelpHasCloseButton As Boolean
        Get
            Return activeHasCloseValue
        End Get
    End Property

    ' The text under the heading as it stands now: the explanation, and the reason while disabled.
    Friend Function ShownNote() As String
        If Enabled OrElse disabledReasonValue = "" Then Return explanationValue
        If explanationValue = "" Then Return disabledReasonValue
        Return explanationValue & Environment.NewLine & disabledReasonValue
    End Function

    Private Sub EnsureHelpButton()
        If helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed Then Return
        Dim b As New GlyphButton With {
            .Glyph = GlyphRef.Vocabulary("app.help"),
            .Tier = 16,
            .IconOnly = True,
            .TabStop = True,
            .TabIndex = 0,
            .Name = "option-help",
            .Margin = New Padding(0)
        }
        AddHandler b.MouseEnter, AddressOf OnHelpButtonMouseEnter
        AddHandler b.MouseLeave, AddressOf OnHelpButtonMouseLeave
        AddHandler b.GotFocus, AddressOf OnHelpButtonGotFocus
        AddHandler b.LostFocus, AddressOf OnHelpButtonLostFocus
        AddHandler b.Click, AddressOf OnHelpButtonClick
        AddHandler b.PreviewKeyDown, AddressOf OnHelpButtonPreviewKeyDown
        helpButtonControl = b
        Controls.Add(b)
    End Sub

    Private Sub RemoveHelpButton()
        If helpButtonControl Is Nothing Then Return
        Dim b = helpButtonControl
        helpButtonControl = Nothing
        RemoveHandler b.MouseEnter, AddressOf OnHelpButtonMouseEnter
        RemoveHandler b.MouseLeave, AddressOf OnHelpButtonMouseLeave
        RemoveHandler b.GotFocus, AddressOf OnHelpButtonGotFocus
        RemoveHandler b.LostFocus, AddressOf OnHelpButtonLostFocus
        RemoveHandler b.Click, AddressOf OnHelpButtonClick
        RemoveHandler b.PreviewKeyDown, AddressOf OnHelpButtonPreviewKeyDown
        Controls.Remove(b)
        b.Dispose()
    End Sub

    Friend Sub RefreshHelpText(Optional dict As Dictionary(Of String, String) = Nothing)
        If helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed Then
            Dim helpWord = ResolveHelpWord(dict)
            helpButtonControl.AccessibleName = helpWord & If(String.IsNullOrEmpty(Text), "", ": " & Text)
        End If
        If activeModeValue <> OptionHelpMode.None AndAlso helpSourceValue IsNot Nothing Then
            ShowHelpPopup(activeModeValue, dict)
        End If
    End Sub

    Private Shared Function ResolveHelpWord(dict As Dictionary(Of String, String)) As String
        If dict IsNot Nothing Then
            Dim v As String = Nothing
            If dict.TryGetValue("vd_mgr_name_help", v) AndAlso v <> "" Then Return v
        End If
        Return Help.ButtonName()
    End Function

    Private Shared Function ResolveCloseWord(dict As Dictionary(Of String, String)) As String
        If dict IsNot Nothing Then
            Dim v As String = Nothing
            If dict.TryGetValue("shell_btn_close", v) AndAlso v <> "" Then Return Localization.Multiline(v)
        End If
        Return Localization.T("shell_btn_close")
    End Function

    Private Sub Relayout()
        PositionHelpButton()
        If Parent IsNot Nothing Then Parent.PerformLayout()
        Invalidate()
    End Sub

    ' The explanation's role: the caption role one step smaller (9 pt, 12 px at 96 dpi), made once per dpi.
    Private Function NoteFont() As Font
        Dim dpi = Ui.DpiFor(Me)
        If noteFontValue Is Nothing OrElse noteFontDpi <> dpi Then
            If noteFontValue IsNot Nothing Then noteFontValue.Dispose()
            noteFontValue = Theme.FontCaption(dpi)
            noteFontDpi = dpi
        End If
        Return noteFontValue
    End Function

    Private Function CaptionFlags() As TextFormatFlags
        Return TextFormatFlags.Left Or TextFormatFlags.Top Or TextFormatFlags.WordBreak Or TextFormatFlags.NoPadding Or
               If(UseMnemonic, TextFormatFlags.HidePrefix, TextFormatFlags.NoPrefix)
    End Function

    Private Const NoteFlags As TextFormatFlags = TextFormatFlags.Left Or TextFormatFlags.Top Or TextFormatFlags.WordBreak Or
                                                 TextFormatFlags.NoPadding Or TextFormatFlags.NoPrefix

    ' Where each part sits, laid out left to right (the paint and the hit test mirror it in a
    ' right-to-left layout). Exposed so the self-test reads the geometry without reading pixels.
    Friend Structure OptionLayout
        Public Box As Rectangle
        Public GlyphSquare As Rectangle
        Public Caption As Rectangle
        Public HelpButton As Rectangle
        Public Note As Rectangle
        Public Size As Size
    End Structure

    Private Function HelpButtonSidePx() As Integer
        Dim gp = Ui.Px(Me, UiTokens.Scaled(16))
        Dim pad = Ui.Px(Me, UiTokens.Scaled(5))
        Return Math.Max(gp + 2 * pad + 2, Ui.Px(Me, UiTokens.Target()))
    End Function

    ' The layout for a control this wide (Integer.MaxValue: as wide as the text wants).
    Friend Function LayoutFor(available As Integer) As OptionLayout
        Dim r As New OptionLayout
        Dim boxPx = Ui.Px(Me, UiTokens.OptionBox())
        Dim cellGap = Ui.Px(Me, UiTokens.OptionCellGap())
        Dim targetPx = Ui.Px(Me, UiTokens.Target())
        Dim glyphPx = If(glyphValue Is Nothing, 0, Ui.Px(Me, UiTokens.CaptionGlyph()))
        Dim cellX = boxPx + cellGap
        Dim headX = cellX + If(glyphPx > 0, glyphPx + cellGap, 0)
        Dim minText = Ui.Px(Me, 40)
        Dim cellWidth = If(available = Integer.MaxValue, Integer.MaxValue, Math.Max(minText, available - cellX))
        Dim captionWidth = If(available = Integer.MaxValue, Integer.MaxValue, Math.Max(minText, available - headX))

        Dim flags = CaptionFlags()
        Dim lineH = TextRenderer.MeasureText("Ag", Font, New Size(Integer.MaxValue, Integer.MaxValue), flags).Height

        If Not HasHelp Then
            Dim cap = If(String.IsNullOrEmpty(Text), Size.Empty,
                         TextRenderer.MeasureText(Text, Font, New Size(captionWidth, Integer.MaxValue), flags))
            Dim rowH = Math.Max(lineH, Math.Max(boxPx, glyphPx))
            Dim top = Math.Max(0, (targetPx - rowH) \ 2)
            Dim mid = top + rowH \ 2
            r.Box = New Rectangle(0, mid - boxPx \ 2, boxPx, boxPx)
            If glyphPx > 0 Then r.GlyphSquare = New Rectangle(cellX, mid - glyphPx \ 2, glyphPx, glyphPx)
            r.Caption = New Rectangle(headX, mid - lineH \ 2, cap.Width, cap.Height)
            Dim headBottom = Math.Max(r.Box.Bottom, Math.Max(r.Caption.Bottom, r.GlyphSquare.Bottom))
            Dim bottom = headBottom
            Dim note = ShownNote()
            If note <> "" Then
                Dim n = TextRenderer.MeasureText(note, NoteFont(), New Size(cellWidth, Integer.MaxValue), NoteFlags)
                r.Note = New Rectangle(cellX, headBottom + Ui.Px(Me, UiTokens.OptionExplanationGap()), n.Width, n.Height)
                bottom = r.Note.Bottom
            End If
            Dim w = Math.Max(r.Box.Right, Math.Max(r.Caption.Right, r.Note.Right)) + 1
            r.Size = New Size(w, Math.Max(targetPx, bottom + top))
            Return r
        End If

        Dim helpSide = HelpButtonSidePx()
        Dim wrappedHelp = False
        Dim capInline = Size.Empty
        Dim inlineAvail = If(available = Integer.MaxValue, Integer.MaxValue, available - headX - cellGap - helpSide - 1)
        If available = Integer.MaxValue OrElse inlineAvail >= Ui.Px(Me, UiTokens.Scaled(80)) Then
            capInline = If(String.IsNullOrEmpty(Text), Size.Empty,
                           TextRenderer.MeasureText(Text, Font, New Size(inlineAvail, Integer.MaxValue), flags))
            Dim neededRight = If(String.IsNullOrEmpty(Text), headX + helpSide + 1, headX + capInline.Width + cellGap + helpSide + 1)
            If available <> Integer.MaxValue AndAlso neededRight > available Then wrappedHelp = True
        Else
            wrappedHelp = True
        End If

        Dim topPad As Integer
        If wrappedHelp Then
            Dim cap = If(String.IsNullOrEmpty(Text), Size.Empty,
                         TextRenderer.MeasureText(Text, Font, New Size(captionWidth, Integer.MaxValue), flags))
            Dim rowH = Math.Max(lineH, Math.Max(boxPx, glyphPx))
            topPad = Math.Max(0, (targetPx - rowH) \ 2)
            Dim mid = topPad + rowH \ 2
            r.Box = New Rectangle(0, mid - boxPx \ 2, boxPx, boxPx)
            If glyphPx > 0 Then r.GlyphSquare = New Rectangle(cellX, mid - glyphPx \ 2, glyphPx, glyphPx)
            r.Caption = New Rectangle(headX, mid - lineH \ 2, cap.Width, cap.Height)
            Dim capBottom = Math.Max(r.Box.Bottom, Math.Max(r.Caption.Bottom, r.GlyphSquare.Bottom))
            r.HelpButton = New Rectangle(cellX, capBottom + Ui.Px(Me, UiTokens.OptionExplanationGap()), helpSide, helpSide)
        Else
            Dim rowH = Math.Max(lineH, Math.Max(boxPx, Math.Max(glyphPx, helpSide)))
            topPad = Math.Max(0, (targetPx - rowH) \ 2)
            Dim mid = topPad + rowH \ 2
            r.Box = New Rectangle(0, mid - boxPx \ 2, boxPx, boxPx)
            If glyphPx > 0 Then r.GlyphSquare = New Rectangle(cellX, mid - glyphPx \ 2, glyphPx, glyphPx)
            r.Caption = New Rectangle(headX, mid - lineH \ 2, capInline.Width, capInline.Height)
            Dim helpX = If(String.IsNullOrEmpty(Text), headX, r.Caption.Right + cellGap)
            r.HelpButton = New Rectangle(helpX, Math.Max(0, mid - helpSide \ 2), helpSide, helpSide)
        End If

        Dim headEndBottom = Math.Max(r.Box.Bottom, Math.Max(r.Caption.Bottom, Math.Max(r.GlyphSquare.Bottom, r.HelpButton.Bottom)))
        Dim endBottom = headEndBottom
        Dim noteText = ShownNote()
        If noteText <> "" Then
            Dim n = TextRenderer.MeasureText(noteText, NoteFont(), New Size(cellWidth, Integer.MaxValue), NoteFlags)
            r.Note = New Rectangle(cellX, headEndBottom + Ui.Px(Me, UiTokens.OptionExplanationGap()), n.Width, n.Height)
            endBottom = r.Note.Bottom
        End If
        Dim totalW = Math.Max(r.Box.Right, Math.Max(r.Caption.Right, Math.Max(r.HelpButton.Right, r.Note.Right))) + 1
        r.Size = New Size(totalW, Math.Max(targetPx, endBottom + topPad))
        Return r
    End Function

    Private Sub PositionHelpButton()
        If helpButtonControl Is Nothing OrElse helpButtonControl.IsDisposed Then Return
        Dim avail = If(Width > 0, Width, GetPreferredSize(Size.Empty).Width)
        Dim r = LayoutFor(avail)
        Dim b = Mirror(r.HelpButton)
        If helpButtonControl.Bounds <> b Then helpButtonControl.Bounds = b
    End Sub

    ' The base class applies MaximumSize and MinimumSize to the size it computes; an override has to
    ' apply them itself. The text wraps in MaximumSize.Width, or - for an option docked across its
    ' container - in the width the dock layout proposes, so the height asked for is the wrapped one.
    Public Overrides Function GetPreferredSize(proposedSize As Size) As Size
        Dim limit = If(MaximumSize.Width > 0, MaximumSize.Width, Integer.MaxValue)
        Dim spans = Dock = DockStyle.Top OrElse Dock = DockStyle.Bottom OrElse Dock = DockStyle.Fill
        If spans AndAlso proposedSize.Width > 1 Then limit = Math.Min(limit, proposedSize.Width)
        Dim s = LayoutFor(limit).Size
        Dim w = s.Width
        Dim h = s.Height
        If MaximumSize.Width > 0 Then w = Math.Min(w, MaximumSize.Width)
        If MaximumSize.Height > 0 Then h = Math.Min(h, MaximumSize.Height)
        Return New Size(Math.Max(w, MinimumSize.Width), Math.Max(h, MinimumSize.Height))
    End Function

    ' The places a pointer click toggles the option (section 3.1): the heading band from the reading
    ' start to the end of the caption - the box, the glyph and the name - above the explanation. The
    ' help button, the explanation, the space after the caption and the background below do not toggle.
    Friend Function TogglesAt(pt As Point) As Boolean
        Dim r = LayoutFor(Width)
        Dim x = If(RightToLeft = RightToLeft.Yes, Width - 1 - pt.X, pt.X)
        If HasHelp AndAlso r.HelpButton.Contains(x, pt.Y) Then Return False
        Dim capBottom = Math.Max(r.Box.Bottom, Math.Max(r.Caption.Bottom, r.GlyphSquare.Bottom))
        Dim bandBottom = Height
        If r.Note.Height > 0 Then bandBottom = Math.Min(bandBottom, r.Note.Top)
        If HasHelp AndAlso r.HelpButton.Top >= capBottom Then bandBottom = Math.Min(bandBottom, r.HelpButton.Top)
        Dim bandRight = Math.Max(r.Box.Right, Math.Max(r.Caption.Right, r.GlyphSquare.Right))
        Return x >= 0 AndAlso x < bandRight AndAlso pt.Y >= 0 AndAlso pt.Y < bandBottom
    End Function

    Private Function Mirror(r As Rectangle) As Rectangle
        If RightToLeft <> RightToLeft.Yes Then Return r
        Return New Rectangle(Width - r.Right, r.Top, r.Width, r.Height)
    End Function

    ' The colours of one paint, read from the palette in force (section 3.5): the outline and the check
    ' reach 3:1 on the surface, the caption and the explanation 4.5:1; a disabled option draws its box and
    ' name in the disabled ink and an unfilled check, so unchecked, checked and disabled differ by shape
    ' as well as by colour.
    Friend Structure OptionColours
        Public Outline As Color
        Public Fill As Color
        Public Filled As Boolean
        Public Mark As Color
        Public Caption As Color
        Public Note As Color
    End Structure

    Friend Function ColoursFor(p As Theme.Palette) As OptionColours
        Dim c As New OptionColours
        c.Note = p.MutedText
        If Not Enabled Then
            c.Outline = p.TextDisabled
            c.Mark = p.TextDisabled
            c.Caption = p.TextDisabled
            c.Filled = False
            Return c
        End If
        c.Outline = If(hot, p.Text, p.MutedText)
        c.Fill = p.Accent
        c.Filled = True
        c.Mark = p.AccentText
        ' A caller may colour the caption (a destructive option that is on); otherwise it is text.
        c.Caption = If(ForeColor.A = 255, ForeColor, p.Text)
        Return c
    End Function

    Private Function BoxPath(box As RectangleF) As Drawing2D.GraphicsPath
        Dim path As New Drawing2D.GraphicsPath()
        Dim d = CSng(Math.Max(2, 2 * Ui.Px(Me, UiTokens.Scaled(2))))
        d = Math.Min(d, Math.Min(box.Width, box.Height))
        path.AddArc(box.Left, box.Top, d, d, 180, 90)
        path.AddArc(box.Right - d, box.Top, d, d, 270, 90)
        path.AddArc(box.Right - d, box.Bottom - d, d, d, 0, 90)
        path.AddArc(box.Left, box.Bottom - d, d, d, 90, 90)
        path.CloseFigure()
        Return path
    End Function

    Protected Overrides Sub OnPaint(e As PaintEventArgs)
        Dim p = Theme.Current
        Dim g = e.Graphics
        Dim back = If(BackColor.A = 255, BackColor, If(Parent IsNot Nothing, Parent.BackColor, p.Surface))
        Using b As New SolidBrush(back)
            g.FillRectangle(b, ClientRectangle)
        End Using
        Dim r = LayoutFor(Width)
        Dim c = ColoursFor(p)
        Dim rtl = RightToLeft = RightToLeft.Yes
        Dim box = Mirror(r.Box)
        Dim marked = CheckState <> CheckState.Unchecked
        Dim stroke = CSng(Math.Max(1, Ui.Px(Me, 1)))

        g.SmoothingMode = Drawing2D.SmoothingMode.AntiAlias
        Using path = BoxPath(New RectangleF(box.X + stroke / 2.0F, box.Y + stroke / 2.0F, box.Width - stroke, box.Height - stroke))
            If marked AndAlso c.Filled Then
                Using b As New SolidBrush(c.Fill)
                    g.FillPath(b, path)
                End Using
            End If
            Using pen As New Pen(If(marked AndAlso c.Filled, c.Fill, c.Outline), stroke)
                g.DrawPath(pen, path)
            End Using
        End Using
        If marked Then
            Using pen As New Pen(c.Mark, CSng(Math.Max(1.5, box.Width / 9.0)))
                pen.StartCap = Drawing2D.LineCap.Round
                pen.EndCap = Drawing2D.LineCap.Round
                pen.LineJoin = Drawing2D.LineJoin.Round
                If CheckState = CheckState.Indeterminate Then
                    g.DrawLine(pen, box.Left + box.Width * 0.25F, box.Top + box.Height * 0.5F,
                               box.Left + box.Width * 0.75F, box.Top + box.Height * 0.5F)
                Else
                    g.DrawLines(pen, New PointF() {
                        New PointF(box.Left + box.Width * 0.24F, box.Top + box.Height * 0.53F),
                        New PointF(box.Left + box.Width * 0.43F, box.Top + box.Height * 0.71F),
                        New PointF(box.Left + box.Width * 0.77F, box.Top + box.Height * 0.31F)})
                End If
            End Using
        End If
        g.SmoothingMode = Drawing2D.SmoothingMode.Default

        If glyphValue IsNot Nothing Then Glyphs.Draw(g, glyphValue, Mirror(r.GlyphSquare), c.Caption)
        Dim direction = If(rtl, TextFormatFlags.Right Or TextFormatFlags.RightToLeft, TextFormatFlags.Left)
        If r.Caption.Width > 0 Then
            Dim capBox = Mirror(New Rectangle(r.Caption.X, r.Caption.Y, r.Caption.Width + 1, r.Caption.Height))
            TextRenderer.DrawText(g, Text, Font, capBox, c.Caption, CaptionFlags() Or direction)
            If Focused AndAlso ShowFocusCues Then
                ControlPaint.DrawFocusRectangle(g, Rectangle.Inflate(capBox, 2, 1), c.Caption, back)
            End If
        End If
        If r.Note.Width > 0 Then
            Dim noteBox = Mirror(New Rectangle(r.Note.X, r.Note.Y, r.Note.Width + 1, r.Note.Height))
            TextRenderer.DrawText(g, ShownNote(), NoteFont(), noteBox, c.Note, NoteFlags Or direction)
        End If
    End Sub

    Protected Overrides Sub OnMouseDown(mevent As MouseEventArgs)
        pressedOnHeading = TogglesAt(mevent.Location)
        MyBase.OnMouseDown(mevent)
    End Sub

    ' CheckBox.OnMouseUp hands the click on with the pointer's place; a click that did not both start and
    ' end on the heading is not an activation. Space, a mnemonic and the accessibility action arrive with
    ' no place and toggle as before. A disabled option toggles from no path.
    Protected Overrides Sub OnClick(e As EventArgs)
        If Not Enabled Then Return
        Dim m = TryCast(e, MouseEventArgs)
        If m IsNot Nothing AndAlso Not (pressedOnHeading AndAlso TogglesAt(m.Location)) Then Return
        MyBase.OnClick(e)
    End Sub

    Protected Overrides Sub OnMouseMove(mevent As MouseEventArgs)
        MyBase.OnMouseMove(mevent)
        Dim over = TogglesAt(mevent.Location)
        If over <> hot Then
            hot = over
            Invalidate()
        End If
    End Sub

    Protected Overrides Sub OnMouseLeave(e As EventArgs)
        MyBase.OnMouseLeave(e)
        hot = False
        Invalidate()
    End Sub

    Protected Overrides Sub OnCheckStateChanged(e As EventArgs)
        MyBase.OnCheckStateChanged(e)
        Invalidate()
    End Sub

    Protected Overrides Sub OnEnabledChanged(e As EventArgs)
        MyBase.OnEnabledChanged(e)
        hot = False
        If disabledReasonValue <> "" Then Relayout() Else Invalidate()
    End Sub

    Protected Overrides Sub OnGotFocus(e As EventArgs)
        MyBase.OnGotFocus(e)
        Invalidate()
    End Sub

    Protected Overrides Sub OnLostFocus(e As EventArgs)
        MyBase.OnLostFocus(e)
        Invalidate()
    End Sub

    Protected Overrides Sub OnLayout(levent As LayoutEventArgs)
        MyBase.OnLayout(levent)
        PositionHelpButton()
    End Sub

    Protected Overrides Sub OnSizeChanged(e As EventArgs)
        MyBase.OnSizeChanged(e)
        PositionHelpButton()
    End Sub

    Protected Overrides Sub OnTextChanged(e As EventArgs)
        MyBase.OnTextChanged(e)
        RefreshHelpText()
        PositionHelpButton()
    End Sub

    Protected Overrides Sub OnFontChanged(e As EventArgs)
        MyBase.OnFontChanged(e)
        If helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed Then
            helpButtonControl.Font = Font
        End If
        PositionHelpButton()
    End Sub

    Protected Overrides Sub OnRightToLeftChanged(e As EventArgs)
        MyBase.OnRightToLeftChanged(e)
        If helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed Then
            helpButtonControl.RightToLeft = RightToLeft
        End If
        PositionHelpButton()
        Invalidate()
    End Sub

    Protected Overrides Sub OnDpiChangedAfterParent(e As EventArgs)
        MyBase.OnDpiChangedAfterParent(e)
        Relayout()
    End Sub

    Protected Overrides Sub OnVisibleChanged(e As EventArgs)
        MyBase.OnVisibleChanged(e)
        If Not Visible Then DismissHelp(False)
    End Sub

    ' ---- local option help popup lifecycle (BOOLEAN-OPTION 2.3 section 4) ----------------------

    Private Sub OnHelpButtonMouseEnter(sender As Object, e As EventArgs)
        pointerInHelpButton = True
        StopHoverTimer()
        If activeModeValue = OptionHelpMode.Persistent Then Return
        If suppressHoverUntilLeave Then Return
        ShowHelpPopup(OptionHelpMode.Summary)
    End Sub

    Private Sub OnHelpButtonMouseLeave(sender As Object, e As EventArgs)
        pointerInHelpButton = False
        suppressHoverUntilLeave = False
        If activeModeValue = OptionHelpMode.Summary Then StartHoverTimer()
    End Sub

    Private Sub OnHelpButtonGotFocus(sender As Object, e As EventArgs)
        If suppressFocusSummary Then
            suppressFocusSummary = False
            Return
        End If
        If activeModeValue = OptionHelpMode.Persistent Then Return
        ShowHelpPopup(OptionHelpMode.Summary)
    End Sub

    Private Sub OnHelpButtonLostFocus(sender As Object, e As EventArgs)
        If activeModeValue = OptionHelpMode.Summary AndAlso Not pointerInHelpButton AndAlso Not pointerInPopup Then
            DismissHelp(False)
        End If
    End Sub

    Private Sub OnHelpButtonClick(sender As Object, e As EventArgs)
        If suppressNextHelpClick Then
            suppressNextHelpClick = False
            Return
        End If
        If activeModeValue = OptionHelpMode.Persistent Then
            DismissHelp(True)
        Else
            ShowHelpPopup(OptionHelpMode.Persistent)
        End If
    End Sub

    Private Sub OnHelpButtonPreviewKeyDown(sender As Object, e As PreviewKeyDownEventArgs)
        If e.KeyCode = Keys.Escape AndAlso activeModeValue <> OptionHelpMode.None Then
            e.IsInputKey = True
        End If
    End Sub

    Private Sub OnPopupMouseEnter()
        pointerInPopup = True
        StopHoverTimer()
    End Sub

    Private Sub OnPopupMouseLeave()
        pointerInPopup = False
        If activeModeValue = OptionHelpMode.Summary Then StartHoverTimer()
    End Sub

    Private Sub OnPopupDeactivated()
        If activeModeValue <> OptionHelpMode.Persistent Then Return
        If helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed AndAlso helpButtonControl.IsHandleCreated Then
            If helpButtonControl.RectangleToScreen(helpButtonControl.ClientRectangle).Contains(Control.MousePosition) Then
                suppressNextHelpClick = True
            End If
        End If
        DismissHelp(False)
    End Sub

    Private Sub StartHoverTimer()
        If hoverCloseTimer Is Nothing Then
            hoverCloseTimer = New Timer With {.Interval = 220}
            AddHandler hoverCloseTimer.Tick, Sub()
                                                 StopHoverTimer()
                                                 If activeModeValue = OptionHelpMode.Summary AndAlso Not pointerInHelpButton AndAlso Not pointerInPopup Then
                                                     If helpButtonControl Is Nothing OrElse Not helpButtonControl.Focused Then
                                                         DismissHelp(False)
                                                     End If
                                                 End If
                                             End Sub
        End If
        hoverCloseTimer.Stop()
        hoverCloseTimer.Start()
    End Sub

    Private Sub StopHoverTimer()
        If hoverCloseTimer IsNot Nothing Then hoverCloseTimer.Stop()
    End Sub

    Private Sub ShowHelpPopup(mode As OptionHelpMode, Optional dict As Dictionary(Of String, String) = Nothing)
        If helpSourceValue Is Nothing OrElse mode = OptionHelpMode.None Then Return
        StopHoverTimer()
        suppressNextHelpClick = False
        Dim body = If(mode = OptionHelpMode.Persistent, helpSourceValue.FullText(dict), helpSourceValue.Summary(dict))
        Dim closeWord = ResolveCloseWord(dict)
        If popup IsNot Nothing AndAlso (popup.IsDisposed OrElse popup.Mode <> mode) Then
            Dim old = popup
            popup = Nothing
            old.CloseAndDispose()
        End If
        If popup Is Nothing Then
            popup = New _OptionHelpPopup(mode,
                                         Sub() OnPopupMouseEnter(),
                                         Sub() OnPopupMouseLeave(),
                                         Sub() DismissHelp(True),
                                         Sub() OnPopupEscape(),
                                         Sub() OnPopupDeactivated())
        End If

        Dim owner = FindForm()
        Dim screenArea = Screen.PrimaryScreen.WorkingArea
        Dim workArea = screenArea
        If owner IsNot Nothing AndAlso owner.IsHandleCreated Then
            Dim wa = Screen.FromControl(owner).WorkingArea
            If owner.Visible AndAlso Not owner.Bounds.IntersectsWith(wa) Then
                workArea = New Rectangle(owner.Left - 500, owner.Top - 500, Math.Max(owner.Width + 1000, 1200), Math.Max(owner.Height + 1000, 900))
            Else
                workArea = wa
            End If
        End If

        Dim maxW = Math.Min(Ui.Px(Me, UiTokens.Scaled(340)), Math.Max(Ui.Px(Me, 200), workArea.Width - Ui.Px(Me, 16)))
        popup.Configure(Me, Text, body, closeWord, maxW)

        Dim optionRect = If(IsHandleCreated, RectangleToScreen(ClientRectangle), Bounds)
        Dim buttonRect As Rectangle
        If helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed Then
            If helpButtonControl.IsHandleCreated Then
                buttonRect = helpButtonControl.RectangleToScreen(helpButtonControl.ClientRectangle)
            Else
                buttonRect = New Rectangle(optionRect.Left + helpButtonControl.Left, optionRect.Top + helpButtonControl.Top,
                                           helpButtonControl.Width, helpButtonControl.Height)
            End If
        Else
            buttonRect = optionRect
        End If

        Dim loc = PlacePopup(optionRect, buttonRect, popup.Size, workArea, Ui.Px(Me, UiTokens.OptionExplanationGap()))
        activeModeValue = mode
        activeTextValue = body
        activeHasCloseValue = (mode = OptionHelpMode.Persistent)
        activePopupBoundsValue = New Rectangle(loc, popup.Size)
        popup.Location = loc

        If owner IsNot Nothing AndAlso owner.Visible AndAlso owner.IsHandleCreated Then
            EnsureMessageFilter()
            If Not popup.Visible Then popup.Show(owner)
            If mode = OptionHelpMode.Persistent Then
                popup.Activate()
                popup.FocusClose()
            End If
        End If
    End Sub

    Private Sub OnPopupEscape()
        If activeModeValue = OptionHelpMode.Summary Then
            DismissHelp(False, suppressRehover:=True)
        ElseIf activeModeValue = OptionHelpMode.Persistent Then
            DismissHelp(True)
        End If
    End Sub

    Private Sub EnsureMessageFilter()
        If messageFilter IsNot Nothing Then Return
        messageFilter = New EscapeAndOutsideFilter(Me)
        Application.AddMessageFilter(messageFilter)
    End Sub

    Private Sub RemoveMessageFilter()
        If messageFilter Is Nothing Then Return
        Application.RemoveMessageFilter(messageFilter)
        messageFilter = Nothing
    End Sub

    Friend Sub DismissHelp(returnFocus As Boolean, Optional suppressRehover As Boolean = False)
        StopHoverTimer()
        activeModeValue = OptionHelpMode.None
        activeTextValue = ""
        activePopupBoundsValue = Rectangle.Empty
        activeHasCloseValue = False
        pointerInPopup = False
        If suppressRehover Then suppressHoverUntilLeave = True
        RemoveMessageFilter()
        If popup IsNot Nothing Then
            Dim p = popup
            popup = Nothing
            If Not p.IsDisposed Then p.CloseAndDispose()
        End If
        If returnFocus AndAlso helpButtonControl IsNot Nothing AndAlso Not helpButtonControl.IsDisposed Then
            suppressFocusSummary = True
            Try
                Dim f = FindForm()
                If f IsNot Nothing AndAlso Not f.IsDisposed Then f.ActiveControl = helpButtonControl
                helpButtonControl.Select()
                If helpButtonControl.CanFocus Then helpButtonControl.Focus()
            Finally
                suppressFocusSummary = False
            End Try
        End If
    End Sub

    ' Places the popup below the option aligned to the help button when it fits in the working area,
    ' flips above the option when below overflows, and clamps horizontally without covering the option.
    Friend Shared Function PlacePopup(optionRect As Rectangle, buttonRect As Rectangle, popupSize As Size,
                                      workArea As Rectangle, gap As Integer) As Point
        Dim x = buttonRect.Left
        Dim maxX = Math.Max(workArea.Left, workArea.Right - popupSize.Width)
        x = Math.Max(workArea.Left, Math.Min(x, maxX))

        Dim belowY = optionRect.Bottom + gap
        Dim aboveY = optionRect.Top - gap - popupSize.Height
        Dim y As Integer
        If belowY + popupSize.Height <= workArea.Bottom Then
            y = belowY
        ElseIf aboveY >= workArea.Top Then
            y = aboveY
        Else
            y = Math.Max(workArea.Top, Math.Min(belowY, Math.Max(workArea.Top, workArea.Bottom - popupSize.Height)))
        End If
        Return New Point(x, y)
    End Function

    Friend Shared Function PopupColoursFor(p As Theme.Palette) As Tuple(Of Color, Color, Color)
        Return Tuple.Create(p.Surface, p.Border, p.Text)
    End Function

    ' For the self-test: a pointer click at a point, delivered the way CheckBox.OnMouseUp delivers it.
    Friend Sub ClickAtForTest(pt As Point)
        pressedOnHeading = TogglesAt(pt)
        OnClick(New MouseEventArgs(MouseButtons.Left, 1, pt.X, pt.Y, 0))
    End Sub

    Friend Sub TriggerHelpHoverForTest()
        If Not HasHelp OrElse Not Enabled Then Return
        pointerInHelpButton = True
        suppressHoverUntilLeave = False
        ShowHelpPopup(OptionHelpMode.Summary)
    End Sub

    Friend Sub TriggerHelpFocusForTest()
        If Not HasHelp OrElse Not Enabled Then Return
        OnHelpButtonGotFocus(Me, EventArgs.Empty)
    End Sub

    Friend Sub TriggerHelpPointerIntoPopupForTest()
        If activeModeValue <> OptionHelpMode.Summary Then Return
        OnPopupMouseEnter()
        pointerInHelpButton = False
    End Sub

    Friend Sub TriggerHelpActivateForTest()
        If Not HasHelp OrElse Not Enabled Then Return
        OnHelpButtonClick(Me, EventArgs.Empty)
    End Sub

    Friend Sub TriggerHelpCloseButtonForTest()
        If activeModeValue <> OptionHelpMode.Persistent Then Return
        DismissHelp(True)
    End Sub

    Friend Function TriggerHelpEscapeForTest() As Boolean
        If activeModeValue = OptionHelpMode.None Then Return False
        OnPopupEscape()
        Return True
    End Function

    Protected Overrides Sub Dispose(disposing As Boolean)
        If disposing Then
            DismissHelp(False)
            If hoverCloseTimer IsNot Nothing Then
                hoverCloseTimer.Dispose()
                hoverCloseTimer = Nothing
            End If
            RemoveHelpButton()
            If noteFontValue IsNot Nothing Then
                noteFontValue.Dispose()
                noteFontValue = Nothing
            End If
        End If
        MyBase.Dispose(disposing)
    End Sub

    Private NotInheritable Class EscapeAndOutsideFilter
        Implements IMessageFilter

        Private ReadOnly ownerOption As BooleanOption

        Friend Sub New(ownerOption As BooleanOption)
            Me.ownerOption = ownerOption
        End Sub

        Public Function PreFilterMessage(ByRef m As Message) As Boolean Implements IMessageFilter.PreFilterMessage
            If ownerOption Is Nothing OrElse ownerOption.IsDisposed OrElse ownerOption.activeModeValue = OptionHelpMode.None Then
                Return False
            End If
            Const WM_KEYDOWN As Integer = &H100
            Const WM_LBUTTONDOWN As Integer = &H201
            Const WM_RBUTTONDOWN As Integer = &H204
            Const WM_NCLBUTTONDOWN As Integer = &HA1
            If m.Msg = WM_KEYDOWN AndAlso CType(m.WParam.ToInt64() And &HFFFF, Keys) = Keys.Escape Then
                ownerOption.OnPopupEscape()
                Return True
            End If
            If ownerOption.activeModeValue = OptionHelpMode.Persistent AndAlso
               (m.Msg = WM_LBUTTONDOWN OrElse m.Msg = WM_RBUTTONDOWN OrElse m.Msg = WM_NCLBUTTONDOWN) Then
                Dim pt = Control.MousePosition
                Dim inPopup = ownerOption.popup IsNot Nothing AndAlso Not ownerOption.popup.IsDisposed AndAlso
                              ownerOption.popup.Visible AndAlso ownerOption.popup.Bounds.Contains(pt)
                Dim inBtn = ownerOption.helpButtonControl IsNot Nothing AndAlso Not ownerOption.helpButtonControl.IsDisposed AndAlso
                            ownerOption.helpButtonControl.IsHandleCreated AndAlso
                            ownerOption.helpButtonControl.RectangleToScreen(ownerOption.helpButtonControl.ClientRectangle).Contains(pt)
                If Not inPopup AndAlso Not inBtn Then
                    ownerOption.DismissHelp(False)
                End If
            End If
            Return False
        End Function
    End Class

    ' Prefixed with `_` so SelfTestHelp's Form-class reflection ignores this internal popup surface.
    Private NotInheritable Class _OptionHelpPopup
        Inherits Form

        Friend ReadOnly Mode As OptionHelpMode
        Private ReadOnly innerPanel As Panel
        Private ReadOnly contentTable As TableLayoutPanel
        Private ReadOnly headingLabel As Label
        Private ReadOnly bodyLabel As Label
        Private ReadOnly closeButton As GlyphButton
        Private ReadOnly enterCallback As Action
        Private ReadOnly leaveCallback As Action
        Private ReadOnly closeCallback As Action
        Private ReadOnly escapeCallback As Action
        Private ReadOnly deactivateCallback As Action
        Private ReadOnly themeHandler As Theme.ChangedEventHandler
        Private closingSelf As Boolean = False
        Private popupHeadingFont As Font = Nothing
        Private popupBodyFont As Font = Nothing
        Private popupFontDpi As Integer = 0

        Friend Sub New(mode As OptionHelpMode, onEnter As Action, onLeave As Action, onClose As Action,
                       onEscape As Action, onDeactivate As Action)
            Me.Mode = mode
            Me.enterCallback = onEnter
            Me.leaveCallback = onLeave
            Me.closeCallback = onClose
            Me.escapeCallback = onEscape
            Me.deactivateCallback = onDeactivate

            FormBorderStyle = FormBorderStyle.None
            ShowInTaskbar = False
            StartPosition = FormStartPosition.Manual
            KeyPreview = True
            Padding = New Padding(1)

            innerPanel = New Panel With {.Dock = DockStyle.Fill}
            contentTable = New TableLayoutPanel With {
                .Dock = DockStyle.Fill,
                .ColumnCount = 1,
                .AutoSize = True,
                .AutoSizeMode = AutoSizeMode.GrowAndShrink,
                .Margin = New Padding(0),
                .Padding = New Padding(0)
            }
            contentTable.ColumnStyles.Add(New ColumnStyle(SizeType.Percent, 100))

            headingLabel = New Label With {.AutoSize = True, .UseMnemonic = False, .Visible = (mode = OptionHelpMode.Persistent)}
            bodyLabel = New Label With {.AutoSize = True, .UseMnemonic = False}

            Dim row = 0
            If mode = OptionHelpMode.Persistent Then
                contentTable.RowStyles.Add(New RowStyle(SizeType.AutoSize))
                contentTable.Controls.Add(headingLabel, 0, row)
                row += 1
            End If
            contentTable.RowStyles.Add(New RowStyle(SizeType.AutoSize))
            contentTable.Controls.Add(bodyLabel, 0, row)
            row += 1

            If mode = OptionHelpMode.Persistent Then
                closeButton = New GlyphButton With {
                    .Glyph = GlyphRef.Vocabulary("nav.close"),
                    .Tier = 16,
                    .AutoSize = True,
                    .Anchor = AnchorStyles.Top Or AnchorStyles.Right
                }
                AddHandler closeButton.Click, Sub() Me.closeCallback()
                CancelButton = closeButton
                contentTable.RowStyles.Add(New RowStyle(SizeType.AutoSize))
                contentTable.Controls.Add(closeButton, 0, row)
            End If

            innerPanel.Controls.Add(contentTable)
            Controls.Add(innerPanel)
            HookHover(Me)

            themeHandler = Sub() ApplyTheme()
            AddHandler Theme.Changed, themeHandler
        End Sub

        Protected Overrides ReadOnly Property ShowWithoutActivation As Boolean
            Get
                Return Mode <> OptionHelpMode.Persistent
            End Get
        End Property

        Protected Overrides ReadOnly Property CreateParams As CreateParams
            Get
                Dim cp = MyBase.CreateParams
                cp.ExStyle = cp.ExStyle Or &H80
                If Mode <> OptionHelpMode.Persistent Then cp.ExStyle = cp.ExStyle Or &H8000000
                Return cp
            End Get
        End Property

        Private Sub HookHover(c As Control)
            AddHandler c.MouseEnter, Sub() enterCallback()
            AddHandler c.MouseLeave, Sub() leaveCallback()
            For Each child As Control In c.Controls
                HookHover(child)
            Next
        End Sub

        Friend Sub Configure(ownerOption As Control, headingText As String, bodyText As String, closeText As String, maxPopupWidth As Integer)
            Dim pad = Ui.Px(ownerOption, UiTokens.Scaled(10))
            Dim gap = Ui.Px(ownerOption, UiTokens.Scaled(6))
            Dim contentMax = Math.Max(Ui.Px(ownerOption, 120), maxPopupWidth - 2 * pad - 2)
            innerPanel.Padding = New Padding(pad)

            ApplyTheme()
            Dim dpi = Ui.DpiFor(ownerOption)
            If popupHeadingFont Is Nothing OrElse popupFontDpi <> dpi Then
                If popupHeadingFont IsNot Nothing Then popupHeadingFont.Dispose()
                If popupBodyFont IsNot Nothing Then popupBodyFont.Dispose()
                popupHeadingFont = Theme.FontBodyStrong(dpi)
                popupBodyFont = If(Mode = OptionHelpMode.Persistent, Theme.FontBody(dpi), Theme.FontCaption(dpi))
                popupFontDpi = dpi
            End If
            headingLabel.Font = popupHeadingFont
            bodyLabel.Font = popupBodyFont
            headingLabel.Text = If(headingText, "")
            bodyLabel.Text = If(bodyText, "")
            headingLabel.Margin = New Padding(0, 0, 0, gap)
            bodyLabel.Margin = New Padding(0, 0, 0, If(Mode = OptionHelpMode.Persistent, gap, 0))
            headingLabel.MaximumSize = New Size(contentMax, 0)
            bodyLabel.MaximumSize = New Size(contentMax, 0)

            If closeButton IsNot Nothing Then
                closeButton.Font = popupBodyFont
                closeButton.Text = closeText
                closeButton.AccessibleName = closeText
                closeButton.Margin = New Padding(0)
            End If

            Dim pref = contentTable.GetPreferredSize(New Size(contentMax, 0))
            ClientSize = New Size(Math.Min(maxPopupWidth, pref.Width + 2 * pad + 2), pref.Height + 2 * pad + 2)
        End Sub

        Friend Sub ApplyTheme()
            Dim p = Theme.Current
            BackColor = p.Border
            innerPanel.BackColor = p.Surface
            contentTable.BackColor = p.Surface
            headingLabel.ForeColor = p.Text
            bodyLabel.ForeColor = p.Text
            If closeButton IsNot Nothing Then closeButton.Invalidate()
        End Sub

        Friend Sub FocusClose()
            If closeButton IsNot Nothing AndAlso Not closeButton.IsDisposed Then
                closeButton.Select()
                If closeButton.CanFocus Then closeButton.Focus()
            End If
        End Sub

        Friend Sub CloseAndDispose()
            closingSelf = True
            If Visible Then Hide()
            Dispose()
        End Sub

        Protected Overrides Sub OnDeactivate(e As EventArgs)
            MyBase.OnDeactivate(e)
            If Not closingSelf Then deactivateCallback()
        End Sub

        Protected Overrides Function ProcessCmdKey(ByRef msg As Message, keyData As Keys) As Boolean
            If keyData = Keys.Escape Then
                escapeCallback()
                Return True
            End If
            Return MyBase.ProcessCmdKey(msg, keyData)
        End Function

        Protected Overrides Sub Dispose(disposing As Boolean)
            If disposing Then
                RemoveHandler Theme.Changed, themeHandler
                If popupHeadingFont IsNot Nothing Then
                    popupHeadingFont.Dispose()
                    popupHeadingFont = Nothing
                End If
                If popupBodyFont IsNot Nothing Then
                    popupBodyFont.Dispose()
                    popupBodyFont = Nothing
                End If
            End If
            MyBase.Dispose(disposing)
        End Sub
    End Class
End Class
