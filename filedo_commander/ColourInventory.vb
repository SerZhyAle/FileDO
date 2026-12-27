' Copyright (c) SZA. All rights reserved.

' The element inventory of the colour lab (FILEDO-0586; FILEDO-0587 adds the GUI shell's rows): every
' kind of rendered element, the ink and the surface it is meant to take, and its contrast floor. No
' Commander type appears here, so the file can be linked into another program's tests. A rendered
' element with no row here fails the lab. Disabled elements take DisabledFloor whatever their row says.
Friend NotInheritable Class ColourElement

    Public Const TextFloor As Double = 4.5
    Public Const DisabledFloor As Double = 3.0
    Public Const MarkFloor As Double = 3.0

    Public ReadOnly Property Id As String
    Public ReadOnly Property InkRole As String
    Public ReadOnly Property SurfaceRole As String
    Public ReadOnly Property Floor As Double

    Private Sub New(id As String, inkRole As String, surfaceRole As String, floor As Double)
        Me.Id = id
        Me.InkRole = inkRole
        Me.SurfaceRole = surfaceRole
        Me.Floor = floor
    End Sub

    Private Shared Function Words(id As String, ink As String, surface As String) As ColourElement
        Return New ColourElement(id, ink, surface, TextFloor)
    End Function

    Private Shared Function Mark(id As String, ink As String, surface As String) As ColourElement
        Return New ColourElement(id, ink, surface, MarkFloor)
    End Function

    Private Shared Function Disabled(id As String, ink As String, surface As String) As ColourElement
        Return New ColourElement(id, ink, surface, DisabledFloor)
    End Function

    Public Shared ReadOnly Commander As ColourElement() = {
        Words("menu-bar", "TextPrimary", "SurfaceRaised"),
        Mark("window-buttons", "header.text", "header.surface"),
        Words("menu-item", "TextPrimary", "SurfaceRaised"),
        Words("menu-item-highlighted", "TextPrimary", "SurfaceSelected"),
        Disabled("menu-item-disabled", "TextDisabled", "SurfaceRaised"),
        Words("menu-shortcut", "TextPrimary", "SurfaceRaised"),
        Mark("menu-check", "TextPrimary", "SurfaceRaised"),
        Mark("menu-arrow", "TextPrimary", "SurfaceRaised"),
        Words("context-item", "Windows menu text", "Windows menu"),
        Words("context-item-highlighted", "Windows menu text", "Windows menu highlight"),
        Disabled("context-item-disabled", "Windows gray text", "Windows menu"),
        Words("context-shortcut", "Windows menu text", "Windows menu"),
        Mark("context-check", "Windows menu text", "Windows menu"),
        Words("toolbar", "TextPrimary", "Control"),
        Words("drive-bar", "TextPrimary/TextMuted", "Control/SurfaceSunken"),
        Words("tabs", "TextPrimary/TextMuted", "Control/SurfaceSelected"),
        Words("path", "title.active.text/title.inactive.text/header.text", "title.active.surface/title.inactive.surface/header.surface"),
        Words("status-line", "TextMuted", "SurfaceSunken"),
        Words("info-strip", "TextPrimary", "SurfaceSelected/WarningTint/DangerTint/Control"),
        Words("typing-strip", "TextPrimary", "SurfaceSelected"),
        Words("panel-message", "TextPrimary", "SurfaceRaised/Control"),
        Words("panel-header", "header.text", "header.surface"),
        Words("panel-row", "text", "surface"),
        Words("panel-row-parent", "folder", "surface"),
        Words("panel-row-folder", "folder", "surface"),
        Words("panel-row-hidden", "hidden", "surface"),
        Words("panel-row-marked", "mark.text", "surface"),
        Words("panel-row-cursor", "cursor.text", "cursor.bar"),
        Words("panel-row-cursor-marked", "mark.cursor", "cursor.bar/surface"),
        Words("panel-row-age-minutes", "age.minutes", "surface"),
        Words("panel-row-age-hour", "age.hour", "surface"),
        Words("panel-row-age-day", "age.day", "surface"),
        Words("panel-row-kind-picture", "kind.picture", "surface"),
        Words("panel-row-kind-video", "kind.video", "surface"),
        Words("panel-row-kind-audio", "kind.audio", "surface"),
        Words("panel-row-kind-book", "kind.book", "surface"),
        Words("panel-row-kind-stream", "kind.stream", "surface"),
        Words("panel-row-kind-archive", "kind.archive", "surface"),
        Words("panel-row-kind-document", "kind.document", "surface"),
        Mark("panel-cursor-frame", "cursor.frame", "surface"),
        Mark("panel-mark-bar", "mark.text", "surface"),
        Words("jobs-bar", "jobs.text", "jobs.surface"),
        Words("run-line", "TextPrimary", "SurfaceRaised/Control"),
        Words("key-bar", "keybar.text", "keybar.surface"),
        Words("command-line", "cmdline.text", "cmdline.surface"),
        Words("help-card", "TextPrimary", "SurfaceRaised/Control"),
        Words("help-button", "TextPrimary", "Control"),
        Words("dialog-text", "TextPrimary", "SurfaceWindow"),
        Words("dialog-button", "TextPrimary", "Control"),
        Words("dialog-edit", "TextPrimary", "SurfaceSunken"),
        Words("dialog-list", "TextPrimary", "SurfaceRaised/SurfaceSunken"),
        Mark("scroll-bar", "TextMuted", "SurfaceSunken"),
        Words("dialog-combo", "TextPrimary", "SurfaceSunken"),
        Words("dialog-combo-list", "TextPrimary", "SurfaceRaised/SurfaceSelected"),
        Words("dialog-check", "TextPrimary", "SurfaceWindow"),
        Words("dialog-header", "TextPrimary", "SurfaceRaised"),
        Words("tooltip", "Windows tooltip text", "Windows tooltip")}

    ' The GUI shell (FILEDO-0587): the same floors, filedo_win's elements.
    Public Shared ReadOnly Shell As ColourElement() = {
        Words("rail-group", "TextMuted", "SurfaceRaised"),
        Mark("rail-group-mark", "TextMuted/program.*", "SurfaceRaised"),
        Words("rail-item", "TextPrimary", "SurfaceRaised/SurfaceSelected"),
        Mark("rail-item-mark", "program.*", "SurfaceRaised/SurfaceSelected"),
        Words("search-box", "TextMuted", "SurfaceSunken"),
        Mark("search-mark", "TextMuted", "SurfaceSunken"),
        Words("page-header", "TextPrimary", "SurfaceWindow"),
        Mark("page-header-mark", "program.*", "SurfaceWindow"),
        Words("page-text", "TextPrimary/TextMuted/*Ink", "SurfaceRaised/SurfaceWindow"),
        Mark("page-glyph", "TextPrimary/program.*", "SurfaceRaised/SurfaceWindow"),
        Words("label", "TextPrimary", "SurfaceRaised"),
        Words("label-muted", "TextMuted", "SurfaceRaised"),
        Words("label-status", "*Ink", "SurfaceRaised"),
        Words("badge", "TextPrimary/*Ink", "Control/*Tint"),
        Words("step-header", "Accent", "SurfaceRaised"),
        Words("button", "TextPrimary", "Control"),
        Mark("button-mark", "TextPrimary", "Control"),
        Words("button-accent", "AccentInk", "Accent"),
        Mark("button-accent-mark", "AccentInk", "Accent"),
        Words("button-danger", "SurfaceRaised", "Danger"),
        Mark("button-danger-mark", "SurfaceRaised", "Danger"),
        Disabled("button-disabled", "TextDisabled", "SurfaceWindow"),
        Disabled("button-disabled-mark", "TextDisabled", "SurfaceWindow"),
        Words("checkbox", "TextPrimary", "SurfaceRaised"),
        Mark("checkbox-mark", "TextPrimary", "SurfaceRaised"),
        Disabled("checkbox-disabled", "TextDisabled", "SurfaceRaised"),
        Disabled("checkbox-disabled-mark", "TextDisabled", "SurfaceRaised"),
        Words("radio", "TextPrimary", "SurfaceRaised"),
        Mark("radio-mark", "TextPrimary", "SurfaceRaised"),
        Disabled("radio-disabled", "TextDisabled", "SurfaceRaised"),
        Disabled("radio-disabled-mark", "TextDisabled", "SurfaceRaised"),
        Words("text-box", "TextPrimary", "SurfaceRaised/SurfaceSunken"),
        Disabled("text-box-disabled", "TextDisabled", "SurfaceWindow"),
        Words("combo-box", "TextPrimary", "SurfaceRaised/Control"),
        Mark("combo-box-mark", "TextPrimary", "SurfaceRaised/Control"),
        Disabled("combo-box-disabled", "TextDisabled", "SurfaceWindow"),
        Disabled("combo-box-disabled-mark", "TextDisabled", "SurfaceWindow"),
        Words("password-box", "TextPrimary", "SurfaceRaised"),
        Disabled("password-box-disabled", "TextDisabled", "SurfaceWindow"),
        Mark("progress-bar", "Accent", "Control"),
        Mark("scroll-bar", "Windows scroll arrow", "Windows scroll track"),
        Words("log-view", "TextPrimary/TextMuted", "SurfaceSunken"),
        Words("context-item", "Windows menu text", "Windows menu"),
        Disabled("context-item-disabled", "Windows gray text", "Windows menu"),
        Words("tooltip", "TextPrimary", "SurfaceRaised"),
        Words("combo-list", "TextPrimary", "SurfaceRaised"),
        Words("dialog-text", "TextPrimary", "SurfaceWindow/Control"),
        Mark("dialog-glyph", "TextPrimary", "Control")}

End Class
