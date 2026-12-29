Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Shell

' The three kit 0.15.0 features on Commander's Settings window (FILEDO-0472): "Reset this page" on every
' settings page, "Export all settings" / "Import settings" on the Settings file page, and the parts the
' file is made of. A row takes part in the file when it is an at-once value row of a page that carries
' the person's choices; folders on this PC, passwords, found program copies, window positions, caches
' and history never do. The bars and user commands travel as one part (BarLibrary.ExportPart), kept
' whole so that Undo gives the old part back to BarLibrary.ImportPart.
Public NotInheritable Class CommanderSettingsTransfer

    ' The program's id in the file ("producer" and its "extensions" subtree). Never changes.
    Public Const ProducerId As String = "filedo-commander"
    Public Const BarsPartId As String = "bars"
    Public Const BarsRowId As String = "bars-and-user-commands"
    Public Const ProgramChoicesPartId As String = "program-choices"

    ' Pages whose rows never travel: program copies found on this PC, where the settings live, the
    ' Total Commander files of this PC, the windows at start, and the About page.
    Public Shared ReadOnly LocalPages As String() = {"my-programs", "open-with", "add-ons", "startup-windows", "settings-file", "total-commander", "about"}

    ' The controller of the open window's Settings file page; one per window so that Undo import
    ' outlives a switch to another page.
    Private Shared _controller As SettingsTransferController
    Private Shared _controllerHost As CommanderKitHost
    Private Shared _controllerLanguage As String

    Private Sub New()
    End Sub

    ' Every built page passes here: a settings page gets "Reset this page" and its shareable rows are
    ' marked as portable.
    Public Shared Function Prepare(page As PageContent) As PageContent
        Dim settings = TryCast(page, SettingsPage)
        If settings Is Nothing Then Return page
        settings.ResetThisPage = True
        Return page
    End Function

    ' True for a row that may be written to a settings file.
    Public Shared Function IsShareable(row As SettingBase) As Boolean
        If row Is Nothing OrElse String.IsNullOrEmpty(row.Id) Then Return False
        If row.Id = SettingsPageBars.BarsListRowId Then Return False
        ' REMOTE-CONTROL rule 8 / DEVICE-EXCHANGE item EQ: listening switch never travels in synced settings.
        If row.Id = SettingsPagePanels.ExternalControlSwitchRowId OrElse row.Id = SettingsPagePanels.ExternalControlOpenRowId Then Return False
        ' REMOTE-CONTROL 0.29 rule 32: target access mode is local-only and never imported or exported.
        If row.Id = SettingsPagePanels.AccessModeRowId OrElse row.Id = SettingsPagePanels.AccessModeNoteRowId Then Return False
        ' The sign-in belongs to this PC, and so does publishing (it opens folders): neither travels.
        If row.Id = SettingsPagePanels.AccountRowId OrElse row.Id = SettingsPagePanels.MyDevicesRowId OrElse
           row.Id = SettingsPagePanels.OfferedFoldersRowId OrElse row.Id = SettingsPagePanels.PublishRowId Then Return False
        If TypeOf row Is PathSetting OrElse TypeOf row Is SecretSetting Then Return False
        Return True
    End Function

    ' The pages of the file, each under its page id, plus the bars and portable program-choices parts.
    Public Shared Function Parts(context As SettingsContext) As List(Of TransferPart)
        Dim result As New List(Of TransferPart)()
        Dim barsAdded = False
        For Each entry In CommanderSettings.Pages
            If LocalPages.Contains(entry.Id) Then Continue For
            Dim built = entry.Build(context)
            Dim listPage = TryCast(built, ListPage)
            If listPage IsNot Nothing Then
                Dim above = If(listPage.Above, Array.Empty(Of SettingGroup)())
                If above.Length > 0 Then
                    Dim wrapper As New SettingsPage With {.Groups = above}
                    For Each row In CommanderSettings.AllRows(wrapper)
                        If IsShareable(row) Then row.Portable = True
                    Next
                    result.Add(New TransferPart(entry.Id, CommanderText.T(entry.CaptionKey), wrapper))
                End If
                Continue For
            End If
            Dim page = TryCast(built, SettingsPage)
            If page Is Nothing Then Continue For
            For Each row In CommanderSettings.AllRows(page)
                If IsShareable(row) Then row.Portable = True
            Next
            If entry.Id = BarsPartId Then
                page = WithBarsRow(page, context)
                result.Add(New TransferPart(BarsPartId, CommanderText.T("transfer.bars"), page))
                barsAdded = True
            Else
                result.Add(New TransferPart(entry.Id, CommanderText.T(entry.CaptionKey), page))
            End If
        Next
        If Not barsAdded Then result.Add(New TransferPart(BarsPartId, CommanderText.T("transfer.bars"), BarsPage(context)))
        result.Add(New TransferPart(ProgramChoicesPartId, CommanderText.T("transfer.programChoices"), ProgramChoicesPage(context)))
        Return result
    End Function

    Private Shared Function WithBarsRow(page As SettingsPage, context As SettingsContext) As SettingsPage
        Dim extra = BarsPage(context).Groups
        Dim groups = If(page.Groups, Array.Empty(Of SettingGroup)()).Concat(extra).ToArray()
        Return New SettingsPage With {.Groups = groups, .DraftSets = page.DraftSets, .Commands = page.Commands, .ResetThisPage = page.ResetThisPage}
    End Function

    ' Portable preferences of My programs (twin providers and per-program show/hide switches): kept in a
    ' dedicated part so PC-local executable paths on my-programs never travel in the export file.
    Private Shared Function ProgramChoicesPage(context As SettingsContext) As SettingsPage
        Dim rows As New List(Of SettingBase) From {
            New ChoiceSetting("twin-picture-sheet", CommanderText.T("row.programs.twin.sheet")) With {
                .Portable = True,
                .Choices = Function() New ChoiceItem() {New ChoiceItem("fms", "fms"), New ChoiceItem("cyrflip", "cyrflip")},
                .Read = Function() SettingsPagePrograms.TwinChoice(context.Window.Invoke(), ProgramFinder.TwinSheet),
                .Write = Sub(v) context.Window.Invoke().SetOperationText(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinSheet, If(v = "cyrflip", "cyrflip", "fms")),
                .DefaultValue = Function() "fms"
            },
            New ChoiceSetting("twin-picture-compare", CommanderText.T("row.programs.twin.compare")) With {
                .Portable = True,
                .Choices = Function() New ChoiceItem() {New ChoiceItem("fms", "fms"), New ChoiceItem("cyrflip", "cyrflip")},
                .Read = Function() SettingsPagePrograms.TwinChoice(context.Window.Invoke(), ProgramFinder.TwinCompare),
                .Write = Sub(v) context.Window.Invoke().SetOperationText(ProgramFinder.TwinSettingPrefix & ProgramFinder.TwinCompare, If(v = "cyrflip", "cyrflip", "fms")),
                .DefaultValue = Function() "fms"
            }
        }
        For Each prog In ProgramFinder.Known()
            Dim key = prog.Key
            rows.Add(New BoolSetting("show-program-" & key, String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("row.programs.show"), prog.Name)) With {
                .Portable = True,
                .Read = Function() context.Window.Invoke().IsProgramShown(key),
                .Write = Sub(v) context.Window.Invoke().SetProgramShown(key, v),
                .DefaultValue = Function() True
            })
        Next
        Return New SettingsPage With {.Groups = {New SettingGroup("program-choices-part", "") With {.Rows = rows.ToArray()}}}
    End Function

    ' The bars and user commands as one text row of a page the rail never shows.
    Private Shared Function BarsPage(context As SettingsContext) As SettingsPage
        Dim row As New TextSetting(BarsRowId, CommanderText.T("transfer.bars")) With {
            .Portable = True,
            .VisibleWhen = Function() False,
            .Read = Function() ReadBars(context),
            .Write = Sub(v) WriteBars(context, v)
        }
        Return New SettingsPage With {.Groups = {New SettingGroup("bars-part", "") With {.Rows = {row}}}}
    End Function

    Private Shared Function Library(context As SettingsContext) As BarLibrary
        Dim folder = If(context.Window?.Invoke()?.Store?.Folder, context.Host.Store.Folder)
        Dim bars = New BarLibrary(folder)
        bars.Load()
        Return bars
    End Function

    Friend Shared Function ReadBars(context As SettingsContext) As String
        Return Library(context).ExportPart().ToJsonString()
    End Function

    ' Takes the bars part whole (replace): the kit's Undo writes the old part back the same way. A refused
    ' part changes nothing and throws, so the kit leaves every row as it was and says so.
    Friend Shared Sub WriteBars(context As SettingsContext, value As String)
        Dim bars = Library(context)
        Dim problem = bars.ImportPart(JsonNode.Parse(If(value, "")), True)
        If problem Is Nothing Then bars.Load()
        Dim told = bars.Problems.Select(Function(p) p.Message()).ToList()
        If problem IsNot Nothing Then told.Insert(0, problem.Message())
        If told.Count > 0 Then Diagnostics.Trace.TraceWarning("Bars import: {0}", String.Join("; ", told))
        If problem IsNot Nothing Then Throw New InvalidOperationException(String.Join("; ", told))
    End Sub

    ' The export / import / undo commands of the Settings file page.
    Public Shared Function Commands(context As SettingsContext) As KitCommand()
        Dim lang = context.Host.LanguageCode
        If _controller Is Nothing OrElse _controllerHost IsNot context.Host OrElse Not String.Equals(_controllerLanguage, lang, StringComparison.Ordinal) Then
            _controllerHost = context.Host
            _controllerLanguage = lang
            _controller = New SettingsTransferController(Parts(context), ProducerId,
                                                         Function() CType(context.Host, IKitHost).Strings,
                                                         Function() CType(context.Host, IKitHost).Parts)
        End If
        Return _controller.Commands
    End Function

    ' The self-test's export text (no file picker).
    Friend Shared Function ExportText(context As SettingsContext) As String
        Return SettingsExport.Write(Parts(context), ProducerId, CType(context.Host, IKitHost).Parts)
    End Function

    ' The self-test's import: every part, Merge.
    Friend Shared Function ImportText(context As SettingsContext, text As String) As SettingsImportUndo
        Dim pageParts = Parts(context)
        Dim document = SettingsDocument.Parse(SettingsExport.Bytes(text), ProducerId)
        Dim plan = SettingsImportPlan.Build(pageParts, document, CType(context.Host, IKitHost).Parts,
                                            TryCast(CType(context.Host, IKitHost).Strings, IKitResetStrings))
        Return SettingsImportUndo.Apply(plan, TransferMode.Merge, plan.Parts.Select(Function(p) p.Id).ToList())
    End Function

End Class
