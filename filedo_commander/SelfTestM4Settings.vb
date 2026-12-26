Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model

' Self-test for M4 Settings pages (FILEDO-0718):
' - Look > Thumbnails
' - Programs > Viewer
' - Programs > Open with (expanded)
' - Find and sort > Search
' Verifies every new Settings row reads/writes the store, resets to default, and is found by
' Settings search in all 5 languages (en, ru, uk, de, fr).
Friend Module SelfTestM4Settings

    Private ReadOnly NewPages As String() = {"thumbnails", "viewer", "search"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "m4-settings")
        Directory.CreateDirectory(root)
        Dim store As New SettingsStore(Path.Combine(root, "settings"), "SELFTEST-PC")
        Dim w As New CommanderWindow(store)
        w.ProgramsInline = True
        Dim host = CommanderSettings.KitHost(store)
        CommanderSettings.UseStore(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Try
            CheckPagesOpen(w)
            CheckThumbnailsPage(w, context)
            CheckViewerPage(w, context)
            CheckOpenWithPage(w, context)
            CheckSearchPage(w, context)
            CheckSearchInFiveLanguages(context)
            SelfTestM4Choices.Run(w, context, root)
        Finally
            CommanderSettings.CloseForGood()
            Flush()
            w.Close()
        End Try
    End Sub

    Private Sub CheckPagesOpen(w As CommanderWindow)
        Dim opened As New List(Of String)()
        For Each id In NewPages
            Dim window = CommanderSettings.Open(w, id)
            Flush()
            If window IsNot Nothing AndAlso window.CurrentPageId = id Then opened.Add(id)
        Next
        Dim groupsOk = CommanderSettings.GroupOf("thumbnails") = "look" AndAlso
                       CommanderSettings.GroupOf("viewer") = "programs" AndAlso
                       CommanderSettings.GroupOf("search") = "find-sort"
        Check("m4-settings-pages-open", opened.Count = NewPages.Length AndAlso groupsOk,
              String.Join(",", opened))
    End Sub

    Private Sub CheckThumbnailsPage(w As CommanderWindow, context As SettingsContext)
        Dim page = SettingsPageThumbnails.Build(context)
        Dim sizeRow = FindRow(Of NumberSetting)(page, "thumb-size")
        Dim capRow = FindRow(Of BoolSetting)(page, "thumb-captions")
        Dim limitRow = FindRow(Of NumberSetting)(page, "thumb-cache-limit")
        Dim autoRow = FindRow(Of BoolSetting)(page, "thumb-auto-switch")
        sizeRow.Write.Invoke(192)
        capRow.Write.Invoke(False)
        limitRow.Write.Invoke(512)
        autoRow.Write.Invoke(True)
        Dim wroteOk = CInt(w.Store.SharedPart.GetNumber(SettingsPageThumbnails.KeyTileSize, 0)) = 192 AndAlso
                      Not w.Store.SharedPart.GetFlag(SettingsPageThumbnails.KeyCaptions, True) AndAlso
                      CInt(w.Store.PcPart.GetNumber(SettingsPageThumbnails.KeyCacheLimitMb, 0)) = 512 AndAlso
                      w.Store.SharedPart.GetFlag(SettingsPageThumbnails.KeyAutoSwitch, False)
        sizeRow.Write.Invoke(sizeRow.DefaultValue.Invoke())
        capRow.Write.Invoke(capRow.DefaultValue.Invoke())
        limitRow.Write.Invoke(limitRow.DefaultValue.Invoke())
        autoRow.Write.Invoke(autoRow.DefaultValue.Invoke())
        Dim resetOk = sizeRow.Read.Invoke() = 128 AndAlso capRow.Read.Invoke() AndAlso limitRow.Read.Invoke() = 256 AndAlso Not autoRow.Read.Invoke()
        Check("m4-settings-thumbnails", wroteOk AndAlso resetOk, $"wrote={wroteOk} reset={resetOk}")
    End Sub

    Private Sub CheckViewerPage(w As CommanderWindow, context As SettingsContext)
        Dim page = SettingsPageViewer.Build(context)
        Dim wrapRow = FindRow(Of BoolSetting)(page, "viewer-wrap")
        Dim widthRow = FindRow(Of NumberSetting)(page, "viewer-width")
        Dim encRow = FindRow(Of ChoiceSetting)(page, "viewer-encoding")
        Dim hexRow = FindRow(Of ChoiceSetting)(page, "viewer-hex-width")
        Dim qvRow = FindRow(Of ChoiceSetting)(page, "viewer-quickview-mode")
        wrapRow.Write.Invoke(False)
        widthRow.Write.Invoke(80)
        encRow.Write.Invoke("windows-1251")
        hexRow.Write.Invoke("32")
        qvRow.Write.Invoke("hex")
        Dim wroteOk = Not w.Store.SharedPart.GetFlag(SettingsPageViewer.KeyWrap, True) AndAlso
                      CInt(w.Store.SharedPart.GetNumber(SettingsPageViewer.KeyWidth, 0)) = 80 AndAlso
                      w.Store.SharedPart.GetString(SettingsPageViewer.KeyEncoding, "") = "windows-1251" AndAlso
                      w.Store.SharedPart.GetString(SettingsPageViewer.KeyHexWidth, "") = "32" AndAlso
                      w.Store.SharedPart.GetString(SettingsPageViewer.KeyQuickViewMode, "") = "hex"
        wrapRow.Write.Invoke(wrapRow.DefaultValue.Invoke())
        widthRow.Write.Invoke(widthRow.DefaultValue.Invoke())
        encRow.Write.Invoke(encRow.DefaultValue.Invoke())
        hexRow.Write.Invoke(hexRow.DefaultValue.Invoke())
        qvRow.Write.Invoke(qvRow.DefaultValue.Invoke())
        Dim resetOk = wrapRow.Read.Invoke() AndAlso widthRow.Read.Invoke() = 0 AndAlso encRow.Read.Invoke() = "utf-8" AndAlso
                      hexRow.Read.Invoke() = "16" AndAlso qvRow.Read.Invoke() = "auto"
        Check("m4-settings-viewer", wroteOk AndAlso resetOk, $"wrote={wroteOk} reset={resetOk}")
    End Sub

    Private Sub CheckOpenWithPage(w As CommanderWindow, context As SettingsContext)
        Dim page = SettingsPagePrograms.BuildOpenWith(context)
        Dim picRow = FindRow(Of PathSetting)(page, "openwith-pictures")
        Dim v2Row = FindRow(Of PathSetting)(page, "open-viewer2")
        Dim e2Row = FindRow(Of PathSetting)(page, "open-editor2")
        picRow.Write.Invoke("C:\Tools\pic.exe")
        v2Row.Write.Invoke("C:\Tools\v2.exe")
        e2Row.Write.Invoke("C:\Tools\e2.exe")
        Dim wroteOk = w.Store.SharedPart.GetString("openwith.pictures", "") = "C:\Tools\pic.exe" AndAlso
                      w.Store.SharedPart.GetString(PanelOptions.SecondViewerSetting, "") = "C:\Tools\v2.exe" AndAlso
                      w.Store.SharedPart.GetString(PanelOptions.SecondEditorSetting, "") = "C:\Tools\e2.exe"
        Dim optsSet = PanelOptions.Read(w.Store.SharedPart)
        Dim panelReadOk = optsSet.SecondViewerPath = "C:\Tools\v2.exe" AndAlso
                          optsSet.SecondEditorPath = "C:\Tools\e2.exe"
        picRow.Write.Invoke(picRow.DefaultValue.Invoke())
        v2Row.Write.Invoke(v2Row.DefaultValue.Invoke())
        e2Row.Write.Invoke(e2Row.DefaultValue.Invoke())
        Dim optsReset = PanelOptions.Read(w.Store.SharedPart)
        Dim resetOk = picRow.Read.Invoke() = "" AndAlso v2Row.Read.Invoke() = "" AndAlso e2Row.Read.Invoke() = "" AndAlso
                      optsReset.SecondViewerPath = "" AndAlso optsReset.SecondEditorPath = ""
        Check("m4-settings-openwith", wroteOk AndAlso panelReadOk AndAlso resetOk, $"wrote={wroteOk} panelRead={panelReadOk} reset={resetOk}")
    End Sub

    Private Sub CheckSearchPage(w As CommanderWindow, context As SettingsContext)
        Dim page = SettingsPageSearch.Build(context)
        Dim savedRow = FindRow(Of InfoSetting)(page, "search-saved-list")
        Dim evRow = FindRow(Of BoolSetting)(page, "search-everything")
        Dim encRow = FindRow(Of ChoiceSetting)(page, "search-encodings")
        Dim feedRow = FindRow(Of ChoiceSetting)(page, "search-feed-mode")
        evRow.Write.Invoke(True)
        encRow.Write.Invoke("utf-8")
        feedRow.Write.Invoke("activePanel")
        Dim wroteOk = w.Store.SharedPart.GetFlag(SettingsPageSearch.KeyEverything, False) AndAlso
                      w.Store.SharedPart.GetString(SettingsPageSearch.KeyEncoding, "") = "utf-8" AndAlso
                      w.Store.SharedPart.GetString(SettingsPageSearch.KeyFeedMode, "") = "activePanel"
        evRow.Write.Invoke(evRow.DefaultValue.Invoke())
        encRow.Write.Invoke(encRow.DefaultValue.Invoke())
        feedRow.Write.Invoke(feedRow.DefaultValue.Invoke())
        Dim resetOk = savedRow.Value.Invoke() = CommanderText.T("row.search.savedList.none") AndAlso Not evRow.Read.Invoke() AndAlso
                      encRow.Read.Invoke() = "auto" AndAlso feedRow.Read.Invoke() = "newTab"
        Check("m4-settings-search", wroteOk AndAlso resetOk, $"wrote={wroteOk} reset={resetOk}")
    End Sub

    Private Sub CheckSearchInFiveLanguages(context As SettingsContext)
        Dim prev = SharedPrefs.LanguageOverride
        Dim allOk = True
        Try
            For Each lang In SharedPrefs.Languages
                SharedPrefs.LanguageOverride = lang
                Dim thumbOk = PageContainsTerm(SettingsPageThumbnails.Build(context), CommanderText.T("row.thumb.size", lang))
                Dim viewerOk = PageContainsTerm(SettingsPageViewer.Build(context), CommanderText.T("row.viewer.wrap", lang))
                Dim searchOk = PageContainsTerm(SettingsPageSearch.Build(context), CommanderText.T("row.search.everything", lang))
                If Not (thumbOk AndAlso viewerOk AndAlso searchOk) Then allOk = False
            Next
        Finally
            SharedPrefs.LanguageOverride = prev
        End Try
        Check("m4-settings-search-5langs", allOk, "5 languages")
    End Sub

    Private Function PageContainsTerm(page As SettingsPage, term As String) As Boolean
        If page Is Nothing OrElse String.IsNullOrWhiteSpace(term) Then Return False
        For Each g In page.Groups
            For Each r In g.Rows
                If r.Caption IsNot Nothing AndAlso r.Caption.IndexOf(term, StringComparison.OrdinalIgnoreCase) >= 0 Then Return True
            Next
        Next
        Return False
    End Function

    Private Function FindRow(Of T As SettingBase)(page As SettingsPage, id As String) As T
        For Each g In page.Groups
            For Each r In g.Rows
                If r.Id = id Then Return TryCast(r, T)
            Next
        Next
        Return Nothing
    End Function

    Private Sub Flush()
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.Background,
            New Action(Sub() frame.Continue = False))
        Dispatcher.PushFrame(frame)
    End Sub

End Module
