Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Threading
Imports Sza.UiKit.Model

' The self-test rows of the M5 Settings (FILEDO-0457, run from SelfTestSettings.Run): the Archives page and the
' places and account groups of Drives and network. Every value row reads and writes, goes back to its default
' and is found by search; each choice reaches the program; nothing written holds a password or a token.
' The publishing switch lives in the scratch registry key SelfTest.Run sets.
Friend Module SelfTestM5Settings

    Private ReadOnly ArchiveRows As String() = {
        "archive-enter", "archive-temp-delete", "archive-pack-format", "archive-unpack-folder", "archive-background",
        "archive-kinds-7zip", "archive-kinds-fms"}

    Private ReadOnly PlaceRows As String() = {"drive-disks", "drive-network", "drive-phone", "drive-received", "drive-devices"}

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check("m5-settings:" & name, ok, detail)
    End Sub

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "m5-settings")
        Directory.CreateDirectory(root)
        Dim settings = Path.Combine(root, "settings")
        Dim store As New SettingsStore(settings, "SELFTEST-PC")
        Dim w As New CommanderWindow(store) With {.ProgramsInline = True}
        Dim host = CommanderSettings.KitHost(store)
        CommanderSettings.UseStore(store)
        Dim context As New SettingsContext With {.Host = host, .Window = Function() w}
        Dim savedStore = VirtualDisks.StoreForTest
        Dim sevenKinds = Places.SevenZipKinds
        Dim fmsKinds = Places.FmsKinds
        Try
            VirtualDisks.StoreForTest = False
            CheckRows(context)
            CheckArchiveValues(w, context)
            CheckKinds(w, context)
            CheckPackStart()
            CheckCopies(root)
            CheckPlaces(w, context)
            CheckPublishing(w, context)
            CheckNoSecrets(settings)
        Finally
            VirtualDisks.StoreForTest = savedStore
            Places.SevenZipKinds = sevenKinds
            Places.FmsKinds = fmsKinds
            CommanderSettings.CloseForGood()
            Flush()
            w.Close()
        End Try
    End Sub

    Private Function Rows(context As SettingsContext, pageId As String) As List(Of SettingBase)
        Return CommanderSettings.AllRows(CommanderSettings.Entry(pageId).Build(context)).ToList()
    End Function

    Private Function Row(Of T As SettingBase)(context As SettingsContext, pageId As String, id As String) As T
        Return TryCast(Rows(context, pageId).FirstOrDefault(Function(r) r.Id = id), T)
    End Function

    Private Sub CheckRows(context As SettingsContext)
        Dim page = Rows(context, SettingsPageArchives.PageId)
        Check("archives-rows", page.Select(Function(r) r.Id).SequenceEqual(ArchiveRows) AndAlso
              CommanderSettings.GroupOf(SettingsPageArchives.PageId) = "programs", String.Join(",", page.Select(Function(r) r.Id)))
        Dim drives = Rows(context, "drives-network").Select(Function(r) r.Id).ToList()
        Dim added = PlaceRows.Concat({SettingsPagePanels.AccountRowId, SettingsPagePanels.PublishRowId}).ToList()
        Check("drives-rows", added.All(Function(id) drives.Contains(id)), String.Join(",", drives))
        Dim bare As New List(Of String)()
        Dim lost As New List(Of String)()
        For Each pair In page.Select(Function(r) Tuple.Create(SettingsPageArchives.PageId, r)).
                Concat(Rows(context, "drives-network").Where(Function(r) added.Contains(r.Id)).Select(Function(r) Tuple.Create("drives-network", r)))
            Dim found = pair.Item2
            If String.IsNullOrWhiteSpace(found.HelpAnchor) OrElse found.Keywords Is Nothing OrElse found.Keywords.Length = 0 Then bare.Add(found.Id)
            If Not CommanderSettings.FindRows(context, found.Caption).Contains(pair.Item1 & "/" & found.Id) Then lost.Add(found.Id)
        Next
        Check("help-and-words", bare.Count = 0, String.Join(",", bare))
        Check("search-finds-each", lost.Count = 0, String.Join(",", lost))
        Dim account = Rows(context, "drives-network").Where(Function(r) r.Id = SettingsPagePanels.AccountRowId OrElse r.Id = SettingsPagePanels.PublishRowId)
        Check("account-not-shared", account.All(Function(r) Not CommanderSettingsTransfer.IsShareable(r)))
    End Sub

    Private Sub CheckArchiveValues(w As CommanderWindow, context As SettingsContext)
        Dim wrong As New List(Of String)()
        Dim reads = New Dictionary(Of String, Func(Of Boolean)) From {
            {"archive-enter", Function() w.ArchivesOpenOnEnter},
            {"archive-temp-delete", Function() w.ArchivesDeleteCopies},
            {"archive-unpack-folder", Function() w.ArchivesUnpackFolder},
            {"archive-background", Function() w.ArchivesInBackground}}
        For Each pair In reads
            Dim flag = Row(Of BoolSetting)(context, SettingsPageArchives.PageId, pair.Key)
            Dim started = flag.Read.Invoke() AndAlso pair.Value.Invoke()
            flag.Write.Invoke(False)
            Dim off = Not flag.Read.Invoke() AndAlso Not pair.Value.Invoke()
            flag.Write.Invoke(flag.DefaultValue.Invoke())
            If Not (started AndAlso off AndAlso flag.Read.Invoke() AndAlso pair.Value.Invoke()) Then wrong.Add(pair.Key)
        Next
        Dim format = Row(Of ChoiceSetting)(context, SettingsPageArchives.PageId, "archive-pack-format")
        Dim auto = format.Read.Invoke() = ArchiveOptions.PackAuto
        format.Write.Invoke(ArchiveOptions.PackZip)
        Dim zip = w.ArchivePackFormat = ArchiveOptions.PackZip AndAlso format.Read.Invoke() = ArchiveOptions.PackZip
        format.Write.Invoke(format.DefaultValue.Invoke())
        If Not (auto AndAlso zip AndAlso w.ArchivePackFormat = ArchiveOptions.PackAuto) Then wrong.Add(format.Id)
        Dim temp = Row(Of BoolSetting)(context, SettingsPageArchives.PageId, "archive-temp-delete")
        temp.Write.Invoke(False)
        If Not w.ArchiveViews.KeepUntilExit Then wrong.Add("copies-kept-flag")
        temp.Write.Invoke(True)
        If w.ArchiveViews.KeepUntilExit Then wrong.Add("copies-deleted-flag")
        Check("archive-values", wrong.Count = 0, String.Join(",", wrong))
    End Sub

    Private Sub CheckKinds(w As CommanderWindow, context As SettingsContext)
        Dim seven = Row(Of TextSetting)(context, SettingsPageArchives.PageId, "archive-kinds-7zip")
        Dim fms = Row(Of TextSetting)(context, SettingsPageArchives.PageId, "archive-kinds-fms")
        seven.Write.Invoke(".7z, RAR")
        fms.Write.Invoke("cbz")
        Dim wrote = Places.SevenZipKinds.SequenceEqual({"7z", "rar"}) AndAlso Places.FmsKinds.SequenceEqual({"cbz"}) AndAlso
                    w.Store.SharedPart.GetString(Places.SevenZipKindsSetting) = "7z rar" AndAlso seven.Read.Invoke() = "7z rar"
        seven.Write.Invoke(seven.DefaultValue.Invoke())
        fms.Write.Invoke("")
        Dim reset = Places.SevenZipKinds.SequenceEqual(Places.DefaultSevenZipKinds) AndAlso
                    Places.FmsKinds.SequenceEqual(Places.DefaultFmsKinds) AndAlso
                    w.Store.SharedPart.GetString(Places.SevenZipKindsSetting, "") = "" AndAlso
                    w.Store.SharedPart.GetString(Places.FmsKindsSetting, "") = ""
        Check("kinds", wrote AndAlso reset, $"wrote={wrote} reset={reset}")
    End Sub

    ' The pack window starts on the chosen format, and 7z at the highest level.
    Private Sub CheckPackStart()
        Dim grey As Func(Of String, Brush) = Function(k) Brushes.Gray
        Dim seven = ArchivePackDialog.Build(Nothing, "a.txt", "C:\tmp\a.7z", False, {"USB"}, "en", grey, True, True)
        Dim zip = ArchivePackDialog.Build(Nothing, "a.txt", "C:\tmp\a.zip", False, {"USB"}, "en", grey, True)
        Dim none = ArchivePackDialog.Build(Nothing, "a.txt", "C:\tmp\a.zip", False, {"USB"}, "en", grey, False, True)
        Check("pack-start", seven.Format.SelectedIndex = 1 AndAlso seven.Destination.Text = "C:\tmp\a.7z" AndAlso
              zip.Format.SelectedIndex = 0 AndAlso none.Format.SelectedIndex = 0 AndAlso none.Destination.Text = "C:\tmp\a.zip",
              seven.Destination.Text)
        seven.Window.Close()
        zip.Window.Close()
        none.Window.Close()
    End Sub

    Private Sub CheckCopies(root As String)
        Dim views As New ArchiveViews() With {.Root = Path.Combine(root, "temp"), .KeepUntilExit = True}
        Dim session = Path.Combine(views.Root, "session")
        Directory.CreateDirectory(session)
        views.Release(session)
        Dim kept = Directory.Exists(session)
        views.KeepUntilExit = False
        views.Release(session)
        Check("copies-release", kept AndAlso Not Directory.Exists(session), $"kept={kept}")
    End Sub

    Private Function Tags(w As CommanderWindow) As List(Of String)
        Return w.PlaceMenuItems(w.LeftHost).Select(Function(m) CStr(m.Tag)).ToList()
    End Function

    Private Sub CheckPlaces(w As CommanderWindow, context As SettingsContext)
        Dim wrong As New List(Of String)()
        For Each id In PlaceRows
            Dim flag = Row(Of BoolSetting)(context, "drives-network", id)
            Dim started = flag.Read.Invoke()
            flag.Write.Invoke(False)
            Dim off = Not flag.Read.Invoke() AndAlso Not w.DriveBarShows(flag.Key)
            If Not (started AndAlso off) Then wrong.Add(id)
        Next
        Check("place-values-off", wrong.Count = 0, String.Join(",", wrong))
        Dim hidden = Tags(w)
        Dim menu = w.BuildDriveMenu(w.LeftHost, New List(Of DriveEntry)())
        Dim heading = ExchangeTexts.T("exch.devices", w.LanguageCode)
        Dim myDevicesHeading = PersonalTexts.T("my-devices", w.LanguageCode)
        Dim noDevices = Not menu.Items.OfType(Of MenuItem)().Any(Function(m)
                                                                     Dim h = TryCast(m.Header, String)
                                                                     Return h = heading OrElse h = myDevicesHeading
                                                                 End Function) AndAlso
                        w.LeftHost.ExtraDriveButton.Invoke() Is Nothing
        Check("places-hidden", Not hidden.Contains("place.devices") AndAlso Not hidden.Contains("place.received") AndAlso
              hidden.Contains("place.connect") AndAlso noDevices, String.Join(",", hidden) & " devices-gone=" & noDevices)
        For Each id In PlaceRows
            Dim flag = Row(Of BoolSetting)(context, "drives-network", id)
            flag.Write.Invoke(flag.DefaultValue.Invoke())
        Next
        Check("places-reset", Tags(w).Contains("place.devices") AndAlso w.LeftHost.ExtraDriveButton.Invoke() IsNot Nothing,
              String.Join(",", Tags(w)))
    End Sub

    Private Sub CheckPublishing(w As CommanderWindow, context As SettingsContext)
        Dim publish = Row(Of CustomValueSetting(Of Boolean))(context, "drives-network", SettingsPagePanels.PublishRowId)
        If publish Is Nothing Then
            Check("publish-row", False, "no row")
            Return
        End If
        w.PublishWarningForTest = Function() False
        Dim startsOff = Not publish.Read.Invoke() AndAlso Not publish.DefaultValue.Invoke()
        publish.Write.Invoke(True)
        Dim refused = Not publish.Read.Invoke()
        w.PublishWarningForTest = Function() True
        publish.Write.Invoke(True)
        Dim turnedOn = publish.Read.Invoke() AndAlso ExchangePublish.IsOn()
        publish.Write.Invoke(publish.DefaultValue.Invoke())
        Flush()
        Check("publish-switch", startsOff AndAlso refused AndAlso turnedOn AndAlso Not ExchangePublish.IsOn(),
              $"off={startsOff} refused={refused} on={turnedOn}")
        w.PublishWarningForTest = Nothing
        Check("account-signed-out", SettingsPagePanels.AccountStatus() = CommanderText.T("account.signedOut"), SettingsPagePanels.AccountStatus())
    End Sub

    ' The settings folder after every row was written: no password and no token in any file.
    Private Sub CheckNoSecrets(settings As String)
        Dim bad = If(Directory.Exists(settings), Directory.EnumerateFiles(settings, "*", SearchOption.AllDirectories), Enumerable.Empty(Of String)()).
            Where(Function(f)
                      Dim text = File.ReadAllText(f)
                      Return text.Contains("password", StringComparison.OrdinalIgnoreCase) OrElse text.Contains("token", StringComparison.OrdinalIgnoreCase)
                  End Function).ToList()
        Check("no-secret-in-settings", bad.Count = 0, String.Join(",", bad.Select(Function(f) Path.GetFileName(f))))
    End Sub

    Private Sub Flush()
        Dim frame As New DispatcherFrame()
        Dispatcher.CurrentDispatcher.BeginInvoke(DispatcherPriority.Background,
            New Action(Sub() frame.Continue = False))
        Dispatcher.PushFrame(frame)
    End Sub

End Module
