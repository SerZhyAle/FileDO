Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model

' The kit 0.15.0 features of the Settings window (FILEDO-0472): Reset this page and its Undo, the
' export / import round trip of a font choice, what the exported file never holds, and "Press a key".
Friend Module SelfTestTransfer

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim store As New SettingsStore(Path.Combine(scratch, "settings-transfer"), "SELFTEST-PC")
        Dim owner As New CommanderWindow(store)
        Dim host = CommanderSettings.KitHost(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() owner}
        Try
            CheckReset(context)
            CheckRoundTrip(context)
            CheckKeysPageExportImport(context)
            CheckExcluded(context)
            CheckKeyTester(context)
        Finally
            owner.Close()
        End Try
    End Sub

    Private Function FontSize(context As SettingsContext, ByRef page As SettingsPage) As ChoiceSetting
        page = DirectCast(CommanderSettingsTransfer.Prepare(CommanderSettings.Entry("font-list").Build(context)), SettingsPage)
        Return CommanderSettings.AllRows(page).OfType(Of ChoiceSetting)().First(Function(r) r.Id = "panel-font-size")
    End Function

    Private Sub CheckReset(context As SettingsContext)
        Dim page As SettingsPage = Nothing
        Dim row = FontSize(context, page)
        row.Write.Invoke("12")
        Dim parts = CType(context.Host, IKitHost).Parts
        Dim plan = PageReset.Plan(page, parts)
        Dim planned = plan.Any(Function(e) e.RowId = "panel-font-size")
        Dim undo = PageReset.Apply(page, plan)
        Dim afterReset = row.Read.Invoke()
        Dim restored = undo.Undo()
        Dim afterUndo = row.Read.Invoke()
        Check("settings:page-reset-undo", page.ResetThisPage AndAlso planned AndAlso afterReset = "0" AndAlso restored >= 1 AndAlso afterUndo = "12",
              $"planned={planned} reset={afterReset} undo={afterUndo} restored={restored}")
        row.Write.Invoke("0")
    End Sub

    Private Sub CheckRoundTrip(context As SettingsContext)
        Dim page As SettingsPage = Nothing
        Dim row = FontSize(context, page)
        row.Write.Invoke("12")
        Dim text = CommanderSettingsTransfer.ExportText(context)
        row.Write.Invoke("14")
        Dim changed = row.Read.Invoke()
        Dim result = CommanderSettingsTransfer.ImportText(context, text)
        Dim back = row.Read.Invoke()
        Check("settings:export-import-font", changed = "14" AndAlso back = "12" AndAlso Not result.Failed,
              $"changed={changed} back={back} failed={result.Failed} count={result.Count}")
        row.Write.Invoke("0")
    End Sub

    Private Sub CheckKeysPageExportImport(context As SettingsContext)
        Dim parts = CommanderSettingsTransfer.Parts(context)
        Dim keysPart = parts.FirstOrDefault(Function(p) p.Id = "keys")
        Dim winKeys = If(keysPart Is Nothing, Nothing, CommanderSettings.AllRows(keysPart.Page).OfType(Of BoolSetting)().FirstOrDefault(Function(r) r.Id = "keys-win"))
        If winKeys Is Nothing Then
            Check("settings:export-import-keys-page", False, "keys part or keys-win row missing")
            Return
        End If
        Dim initial = winKeys.Read.Invoke()
        Try
            winKeys.Write.Invoke(True)
            Dim exported = CommanderSettingsTransfer.ExportText(context)
            winKeys.Write.Invoke(False)
            Dim afterChange = winKeys.Read.Invoke()
            Dim result = CommanderSettingsTransfer.ImportText(context, exported)
            Dim restored = winKeys.Read.Invoke()
            Check("settings:export-import-keys-page",
                  exported.Contains("""keys""", StringComparison.Ordinal) AndAlso
                  exported.Contains("""keys-win""", StringComparison.Ordinal) AndAlso
                  Not afterChange AndAlso Not result.Failed AndAlso restored,
                  $"afterChange={afterChange} restored={restored} failed={result.Failed}")
        Finally
            winKeys.Write.Invoke(initial)
        End Try
    End Sub

    Private Sub CheckExcluded(context As SettingsContext)
        Dim text = CommanderSettingsTransfer.ExportText(context)
        Dim found As New List(Of String)()
        For Each id In CommanderSettingsTransfer.LocalPages.Select(Function(p) """" & p & """").Concat({"""settings-folder"""})
            If text.Contains(id, StringComparison.Ordinal) Then found.Add(id)
        Next
        Dim hasBars = text.Contains("""" & CommanderSettingsTransfer.BarsRowId & """", StringComparison.Ordinal)
        Check("settings:export-excludes", found.Count = 0 AndAlso hasBars, $"found={String.Join(",", found)} bars={hasBars}")
    End Sub

    Private Sub CheckKeyTester(context As SettingsContext)
        Dim page = DirectCast(CommanderSettings.Entry("keys").Build(context), ListPage)
        Dim tester = CommanderSettings.AllRows(page).OfType(Of KeyTesterSetting)().FirstOrDefault()
        Dim f5 As New Sza.UiKit.Model.KeyChord With {.VirtualKey = &H74}
        Dim said = If(tester?.Lookup?.Invoke(f5), "")
        Dim wanted = context.Window.Invoke().Actions.Find("files.copy").Name()
        Check("settings:press-a-key", tester IsNot Nothing AndAlso said = wanted, $"said={said} wanted={wanted}")
    End Sub

End Module
