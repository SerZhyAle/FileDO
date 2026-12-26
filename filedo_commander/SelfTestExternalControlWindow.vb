Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' SelfTest for the External control window shell, T1-T5 target view, consent window and queue,
' always-raise dialog, AutomationId inventory and ThemePalette-only styling (FILEDO-0790).
' Builds real WPF windows and controls without calling Show(), cleans up timers and scratch state
' in Finally, and exercises button click handlers directly.
Friend Module SelfTestExternalControlWindow

    Private ReadOnly PaletteRoles As String() = {
        "Accent", "Border", "Control", "Danger", "SurfaceRaised", "SurfaceSelected",
        "SurfaceSunken", "SurfaceWindow", "TextDisabled", "TextMuted", "TextPrimary", "TextSecondary"
    }

    Private Function TestRole() As Func(Of String, Brush)
        Return Function(name As String) ThemePalette.FallbackBrush(name)
    End Function

    Private Function CollectNodes(root As DependencyObject) As List(Of DependencyObject)
        Dim result As New List(Of DependencyObject)()
        Dim seen As New HashSet(Of DependencyObject)()
        Walk(root, result, seen)
        Return result
    End Function

    Private Sub Walk(node As DependencyObject, result As List(Of DependencyObject), seen As HashSet(Of DependencyObject))
        If node Is Nothing OrElse Not seen.Add(node) Then Return
        result.Add(node)
        Dim headered = TryCast(node, HeaderedContentControl)
        If headered IsNot Nothing Then
            Walk(TryCast(headered.Header, DependencyObject), result, seen)
            Walk(TryCast(headered.Content, DependencyObject), result, seen)
        End If
        Dim content = TryCast(node, ContentControl)
        If content IsNot Nothing AndAlso headered Is Nothing Then
            Walk(TryCast(content.Content, DependencyObject), result, seen)
        End If
        Dim items = TryCast(node, ItemsControl)
        If items IsNot Nothing Then
            For Each item In items.Items
                Walk(TryCast(item, DependencyObject), result, seen)
            Next
        End If
        Dim panel = TryCast(node, Panel)
        If panel IsNot Nothing Then
            For Each child As UIElement In panel.Children
                Walk(child, result, seen)
            Next
        End If
        Dim decorator = TryCast(node, Decorator)
        If decorator IsNot Nothing Then
            Walk(decorator.Child, result, seen)
        End If
    End Sub

    Private Function FindAllById(root As DependencyObject, id As String) As List(Of FrameworkElement)
        Return CollectNodes(root).OfType(Of FrameworkElement)().
            Where(Function(fe) String.Equals(AutomationProperties.GetAutomationId(fe), id, StringComparison.Ordinal)).ToList()
    End Function

    Private Function FindById(root As DependencyObject, id As String) As FrameworkElement
        Return FindAllById(root, id).FirstOrDefault()
    End Function

    Private Function AllIds(root As DependencyObject) As List(Of String)
        Return CollectNodes(root).OfType(Of FrameworkElement)().
            Select(Function(fe) AutomationProperties.GetAutomationId(fe)).
            Where(Function(id) Not String.IsNullOrEmpty(id)).ToList()
    End Function

    Private Sub Click(button As Button)
        button.RaiseEvent(New RoutedEventArgs(ButtonBase.ClickEvent))
    End Sub

    Private Function OffPaletteBrushes(root As DependencyObject, role As Func(Of String, Brush)) As List(Of String)
        Dim allowed As New HashSet(Of Color)() From {Colors.Transparent}
        For Each r In PaletteRoles
            Dim b = TryCast(role(r), SolidColorBrush)
            If b IsNot Nothing Then allowed.Add(b.Color)
        Next
        Dim bad As New List(Of String)()
        Dim props As DependencyProperty() = {Control.BackgroundProperty, Control.ForegroundProperty, Control.BorderBrushProperty,
                                             TextBlock.ForegroundProperty, TextBlock.BackgroundProperty,
                                             Panel.BackgroundProperty, Border.BackgroundProperty, Border.BorderBrushProperty}
        For Each node In CollectNodes(root)
            For Each dp In props
                Dim raw = node.ReadLocalValue(dp)
                If raw Is DependencyProperty.UnsetValue Then Continue For
                Dim brush = TryCast(raw, SolidColorBrush)
                If brush IsNot Nothing AndAlso Not allowed.Contains(brush.Color) Then
                    bad.Add(node.GetType().Name & "." & dp.Name & "=" & brush.Color.ToString())
                End If
            Next
        Next
        Return bad
    End Function

    Private NotInheritable Class FakeWindowListener
        Implements IExternalControlListener

        Private ReadOnly _entryId As String
        Private ReadOnly _catalogue As List(Of RemoteControlVerbInfo)
        Private ReadOnly _listedIds As List(Of String)
        Public ReadOnly Calls As New List(Of String)()

        Public Sub New(entryId As String, catalogue As List(Of RemoteControlVerbInfo), Optional listedIds As IEnumerable(Of String) = Nothing)
            _entryId = entryId
            _catalogue = catalogue
            _listedIds = If(listedIds, New String() {"dev-1", "dev-2"}).ToList()
        End Sub

        Public Function ListControllers() As IReadOnlyList(Of ExchangeKitController) Implements IExternalControlListener.ListControllers
            Dim settings = ExternalControlStore.LoadSettings(_entryId)
            Dim result As New List(Of ExchangeKitController)()
            For Each g In settings.Controllers(_entryId)
                Dim access As New Dictionary(Of String, ExchangeKitCommandAccess)(StringComparer.Ordinal)
                For Each v In _catalogue
                    access(v.Name) = ExternalControlStore.ToKitAccess(g.LevelFor(v, _catalogue))
                Next
                result.Add(DirectCast(Activator.CreateInstance(
                    GetType(ExchangeKitController),
                    Reflection.BindingFlags.Instance Or Reflection.BindingFlags.NonPublic,
                    Nothing,
                    New Object() {g.DeviceId, g.DeviceName, True, access},
                    Nothing), ExchangeKitController))
            Next
            Return result.AsReadOnly()
        End Function

        Public Function Allow(deviceId As String) As Boolean Implements IExternalControlListener.Allow
            Calls.Add("allow:" & deviceId)
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim grant = RemoteControlGrant.NewController(deviceId, "key-" & deviceId, deviceId, _catalogue)
            Return ExternalControlStore.TrySaveSettings(current.WithControllerOrDrop(_entryId, grant), _entryId)
        End Function

        Public Function SetAccess(deviceId As String, command As String, access As ExchangeKitCommandAccess) As Boolean Implements IExternalControlListener.SetAccess
            Calls.Add("set:" & deviceId & ":" & command & ":" & access.ToString())
            Dim verb = _catalogue.FirstOrDefault(Function(v) String.Equals(v.Name, command, StringComparison.Ordinal))
            If verb Is Nothing Then Return False
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim existing = current.Controller(_entryId, deviceId)
            If existing Is Nothing Then Return False
            Dim level = CType(CInt(access), RemoteControlGrantLevel)
            Dim updated = existing.WithVerb(verb, level, _catalogue)
            Return ExternalControlStore.TrySaveSettings(current.WithControllerOrDrop(_entryId, updated), _entryId)
        End Function

        Public Function Remove(deviceId As String) As Boolean Implements IExternalControlListener.Remove
            Calls.Add("remove:" & deviceId)
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Return ExternalControlStore.TrySaveSettings(current.WithoutController(_entryId, deviceId), _entryId)
        End Function

        Public Function GetNewDevicesAccess() As IReadOnlyDictionary(Of String, ExchangeKitCommandAccess) Implements IExternalControlListener.GetNewDevicesAccess
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim tpl = current.NewDeviceTemplate(_entryId)
            Dim access As New Dictionary(Of String, ExchangeKitCommandAccess)(StringComparer.Ordinal)
            For Each v In _catalogue
                access(v.Name) = If(tpl Is Nothing, ExchangeKitCommandAccess.NoAccess, ExternalControlStore.ToKitAccess(tpl.LevelFor(v, _catalogue)))
            Next
            Return access
        End Function

        Public Function SetNewDevicesAccess(command As String, access As ExchangeKitCommandAccess) As Boolean Implements IExternalControlListener.SetNewDevicesAccess
            Calls.Add("nd-set:" & command & ":" & access.ToString())
            Dim verb = _catalogue.FirstOrDefault(Function(v) String.Equals(v.Name, command, StringComparison.Ordinal))
            If verb Is Nothing Then Return False
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim tpl = ExternalControlModel.NewDeviceTemplateOrEmpty(current, _entryId, _catalogue)
            Dim updated = tpl.WithVerb(verb, CType(CInt(access), RemoteControlGrantLevel), _catalogue)
            Return ExternalControlStore.TrySaveSettings(current.WithNewDeviceTemplate(_entryId, updated), _entryId)
        End Function

        Public Function ResetNewDevicesAccess() As Boolean Implements IExternalControlListener.ResetNewDevicesAccess
            Calls.Add("nd-reset")
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Return ExternalControlStore.TrySaveSettings(current.WithoutNewDeviceTemplate(_entryId), _entryId)
        End Function

        Public Function AllowAllToAll() As Boolean Implements IExternalControlListener.AllowAllToAll
            Calls.Add("allow-all-to-all")
            Dim current = ExternalControlStore.LoadSettings(_entryId)
            Dim nextSettings = current
            For Each id In _listedIds
                Dim seed = If(nextSettings.Controller(_entryId, id), RemoteControlGrant.EmptyController(id, "key-" & id, id, _catalogue))
                nextSettings = nextSettings.WithControllerOrDrop(_entryId, ExternalControlModel.ApplyBulk(seed, ExternalControlModel.BulkOp.Always, _catalogue))
            Next
            Dim tpl = ExternalControlModel.ApplyBulk(ExternalControlModel.NewDeviceTemplateOrEmpty(nextSettings, _entryId, _catalogue), ExternalControlModel.BulkOp.Always, _catalogue)
            nextSettings = nextSettings.WithNewDeviceTemplate(_entryId, tpl)
            Return ExternalControlStore.TrySaveSettings(nextSettings, _entryId)
        End Function
    End Class

    Friend Sub Run(scratch As String)
        Dim role = TestRole()
        Dim storeDir = Path.Combine(scratch, "extctl-win")
        Directory.CreateDirectory(storeDir)
        Dim store As New SettingsStore(storeDir, "SELFTEST-PC")
        Dim win As ExternalControlWindow = Nothing
        Dim win2 As ExternalControlWindow = Nothing
        Dim win3 As ExternalControlWindow = Nothing
        Dim win4 As ExternalControlWindow = Nothing
        Dim consentWin As ExternalControlConsentWindow = Nothing
        Dim alwaysWin As Window = Nothing
        Dim savedLog = ExternalControlModel.RecentLogPath()
        Try
            ExchangeCommands.SetTakesCommands(False)
            If File.Exists(ExternalControlStore.SettingsPath()) Then File.Delete(ExternalControlStore.SettingsPath())
            If File.Exists(savedLog) Then File.Delete(savedLog)
            For Each p In ExternalControlConsent.Pending()
                ExternalControlConsent.Resolve(p.Id, False)
            Next
            ExternalControlModel.TakeUndo()

            win = New ExternalControlWindow(store, "en", role, "1.0", Sub()
                                                                       End Sub, Sub()
                                                                                End Sub, Sub()
                                                                                         End Sub, Sub(b)
                                                                                                  End Sub)
            Dim closeButton = TryCast(FindById(win, "close"), Button)
            Dim hasForbiddenButton = CollectNodes(win).OfType(Of Button)().Any(Function(b)
                                                                                   Dim text = If(TryCast(b.Content, String), "").Trim().ToLowerInvariant()
                                                                                   Return text = "save" OrElse text = "apply" OrElse text = "ok" OrElse text = "refresh"
                                                                               End Function)
            SelfTest.Check("extctl:win-shell",
                           Math.Abs(win.Width - 720) < 0.01 AndAlso Math.Abs(win.Height - 600) < 0.01 AndAlso
                           Math.Abs(win.MinWidth - 560) < 0.01 AndAlso Math.Abs(win.MinHeight - 480) < 0.01 AndAlso
                           win.ResizeMode = ResizeMode.CanResize AndAlso
                           win.Title = ExternalControlTexts.T("name", "en") AndAlso
                           win.ControlSlot IsNot Nothing AndAlso win.ConsentPanel IsNot Nothing AndAlso
                           win.TargetView IsNot Nothing AndAlso closeButton IsNot Nothing AndAlso closeButton.IsCancel AndAlso
                           Not hasForbiddenButton,
                           win.Width & "x" & win.Height & " min " & win.MinWidth & "x" & win.MinHeight & " title=" & win.Title)

            ' View switcher memory and Settings-ON override.
            Dim firstView = win.CurrentView
            win.ShowView(ExternalControlWindow.ViewThis, focusT3:=False, save:=True)
            win2 = New ExternalControlWindow(store, "en", role, "1.0", Nothing, Nothing, Nothing, Nothing)
            Dim reopenedView = win2.CurrentView
            store.PcPart.SetString("extctl.view", ExternalControlWindow.ViewControl)
            store.PcPart.Save()
            win3 = New ExternalControlWindow(store, "en", role, "1.0", Nothing, Nothing, Nothing, Nothing, viewThisAtT3:=True)
            SelfTest.Check("extctl:win-views",
                           firstView = ExternalControlWindow.ViewControl AndAlso
                           reopenedView = ExternalControlWindow.ViewThis AndAlso
                           win3.CurrentView = ExternalControlWindow.ViewThis,
                           firstView & " -> " & reopenedView & " -> " & win3.CurrentView)

            ' Placement save/restore and off-screen guard.
            win.Width = 800
            win.Height = 640
            win.Left = SystemParameters.VirtualScreenLeft + 40
            win.Top = SystemParameters.VirtualScreenTop + 40
            win.SavePlacement()
            win4 = New ExternalControlWindow(store, "en", role, "1.0", Nothing, Nothing, Nothing, Nothing)
            Dim restoredOk = Math.Abs(win4.Width - 800) < 0.01 AndAlso Math.Abs(win4.Height - 640) < 0.01
            ' Closing saves the placement, so close before planting the off-screen one.
            win4.Close()
            store.PcPart.SetNumber("extctl.win.left", -50000)
            store.PcPart.SetNumber("extctl.win.top", -50000)
            store.PcPart.Save()
            win4 = New ExternalControlWindow(store, "en", role, "1.0", Nothing, Nothing, Nothing, Nothing)
            SelfTest.Check("extctl:win-placement", restoredOk AndAlso win4.WindowStartupLocation <> WindowStartupLocation.Manual,
                           win4.Width & "x" & win4.Height & " loc=" & win4.WindowStartupLocation.ToString())

            ' Section order (t1, t3, t4, t5 in TargetView; t2 docked above bodyHost) and T4 collapsed.
            Dim expanders = win.TargetView.Panel.Children.OfType(Of Expander)().ToList()
            Dim sectionIds = expanders.Select(Function(ex) AutomationProperties.GetAutomationId(TryCast(ex.Header, DependencyObject))).ToList()
            Dim rootDock = TryCast(win.Content, DockPanel)
            Dim t2Index = If(rootDock Is Nothing, -1, rootDock.Children.IndexOf(win.ConsentPanel.Panel))
            Dim bodyIndex = If(rootDock Is Nothing, -1, rootDock.Children.Count - 1)
            SelfTest.Check("extctl:win-order",
                           sectionIds.SequenceEqual({"t1", "t3", "t4", "t5"}) AndAlso
                           expanders(0).IsExpanded AndAlso expanders(1).IsExpanded AndAlso
                           Not expanders(2).IsExpanded AndAlso expanders(3).IsExpanded AndAlso
                           t2Index >= 0 AndAlso t2Index < bodyIndex,
                           String.Join(",", sectionIds) & " t2@" & t2Index & "/" & bodyIndex)

            ' T1 states and T3 off/empty states.
            Dim offOk = FindById(win, "state-off").Visibility = Visibility.Visible AndAlso
                        FindById(win, "open-exchange").Visibility = Visibility.Collapsed AndAlso
                        FindById(win, "sign-in").Visibility = Visibility.Collapsed AndAlso
                        FindById(win, "t3-off").Visibility = Visibility.Visible
            ExchangeCommands.SetTakesCommands(True)
            win.TargetView.RefreshLive()
            Dim onNoServerOk = FindById(win, "state-no-server").Visibility = Visibility.Visible AndAlso
                               FindById(win, "open-exchange").Visibility = Visibility.Visible AndAlso
                               FindById(win, "t3-empty").Visibility = Visibility.Visible
            SelfTest.Check("extctl:win-t1-states", offOk AndAlso onNoServerOk, "off=" & offOk & " noServer=" & onNoServerOk)

            ' WINDOW.md 0.27 W23: the state line under the view switch follows T1, in view-control only.
            Dim viewState = TryCast(FindById(win, "view-state"), TextBlock)
            win.ShowView(ExternalControlWindow.ViewControl)
            Dim stateRepeated = viewState IsNot Nothing AndAlso viewState.Visibility = Visibility.Visible AndAlso
                                viewState.Text = ExternalControlTexts.T("state-no-server", "en")
            win.ShowView(ExternalControlWindow.ViewThis)
            SelfTest.Check("extctl:win-view-state", stateRepeated AndAlso viewState.Visibility = Visibility.Collapsed,
                           If(viewState Is Nothing, "absent", viewState.Text))

            ' W24: no account shows c1-no-account and its action instead of c1-empty.
            Dim opened = 0
            Dim lonely As New ExternalControlControllerView("en", role, store, Sub() opened += 1, Function() False)
            Click(DirectCast(FindById(lonely.Panel, "c1-open-exchange"), Button))
            SelfTest.Check("extctl:ctrl-c1-no-account",
                           FindById(lonely.Panel, "c1-empty").Visibility = Visibility.Collapsed AndAlso
                           FindById(lonely.Panel, "c1-no-account") IsNot Nothing AndAlso opened = 1,
                           "opened=" & opened)

            ' T3 with two synthetic devices: picker order, ids, mixed, asks-here without always.
            Dim dev1 As New ExchangeDeviceRow() With {.DeviceId = "dev-1", .Name = "Phone", .Product = "fms", .Presence = "online", .IsThisDevice = False}
            Dim dev2 As New ExchangeDeviceRow() With {.DeviceId = "dev-2", .Name = "Laptop", .Product = "filedo", .Presence = "offline", .IsThisDevice = False}
            win.TargetView.ApplyDevices({dev1, dev2})
            Dim picker = TryCast(FindById(win, "t3-for"), ComboBox)
            Dim pickerIds = If(picker Is Nothing, New List(Of String)(),
                               picker.Items.OfType(Of ComboBoxItem)().Select(Function(i) AutomationProperties.GetAutomationId(i)).ToList())
            Dim pickerNames = If(picker Is Nothing, New List(Of String)(),
                                 picker.Items.OfType(Of ComboBoxItem)().Select(Function(i) AutomationProperties.GetName(i)).ToList())
            Dim hasPresenceAndTransport = pickerNames.Count = 4 AndAlso
                pickerNames(1).Contains(ExternalControlTexts.T("new-devices", "en")) AndAlso
                pickerNames(1).Contains(ExternalControlTexts.T("sum-none", "en")) AndAlso
                pickerNames(2).Contains(ExternalControlTexts.T("online", "en")) AndAlso
                pickerNames(2).Contains(ExternalControlTexts.T("transport-server", "en")) AndAlso
                pickerNames(3).Contains("Last seen")
            Dim hasAsksHere = FindById(win, "asks-here") IsNot Nothing
            Dim noOpenFolderAlways = FindById(win, "cell.open-folder.always") Is Nothing
            Dim openFolderRow = FindById(win, "row.open-folder")
            Dim basicsRow = FindById(win, "row.row-basics")
            Dim rowParent = If(basicsRow Is Nothing, Nothing, TryCast(VisualTreeHelper.GetParent(basicsRow), Panel))
            If rowParent Is Nothing AndAlso basicsRow IsNot Nothing Then rowParent = TryCast(basicsRow.Parent, Panel)
            Dim basicsBeforeOpen = rowParent IsNot Nothing AndAlso rowParent.Children.IndexOf(basicsRow) < rowParent.Children.IndexOf(openFolderRow)
            SelfTest.Check("extctl:win-t3-devices",
                           pickerIds.SequenceEqual({"all-devices", "new-devices", "device.1", "device.2"}) AndAlso
                           hasPresenceAndTransport AndAlso hasAsksHere AndAlso noOpenFolderAlways AndAlso basicsBeforeOpen,
                           String.Join(",", pickerIds) & " asksHere=" & hasAsksHere & " noAlways=" & noOpenFolderAlways)

            ' Complete section 3 AutomationId inventory (with no duplicate row/class ids).
            Dim requiredIds As String() = {
                "view-control", "view-this", "close", "t1", "t2", "t3", "t4", "t5",
                "switch", "switch-note", "state-off", "state-no-server", "state-sign-in", "state-offline", "state-ready",
                "open-exchange", "sign-in", "t3-off", "t3-empty", "t3-for", "all-devices", "new-devices", "device.1", "device.2",
                "col-command", "col-none", "col-ask", "col-always",
                "class-safe", "class-reads-user-data",
                "cell.class-safe.none", "cell.class-safe.ask", "cell.class-safe.always",
                "cell.class-reads-user-data.none", "cell.class-reads-user-data.ask", "cell.class-reads-user-data.always",
                "row.row-basics", "cell.row-basics.none", "cell.row-basics.ask", "cell.row-basics.always",
                "row.open-folder", "cell.open-folder.none", "cell.open-folder.ask", "asks-here",
                "bulk-none", "bulk-safe", "bulk-ask", "bulk-always", "bulk-copy", "bulk-all-to-all", "bulk-done", "undo", "save-failed",
                "t5-empty", "open-log"
            }
            Dim present = AllIds(win)
            Dim missingIds = requiredIds.Where(Function(id) Not present.Contains(id)).ToList()
            Dim dupRowIds = {"class-safe", "class-reads-user-data", "row.row-basics", "row.open-folder"}.
                Where(Function(id) FindAllById(win, id).Count <> 1).ToList()
            SelfTest.Check("extctl:win-ids", missingIds.Count = 0 AndAlso dupRowIds.Count = 0,
                           "missing=[" & String.Join(",", missingIds) & "] dup=[" & String.Join(",", dupRowIds) & "]")

            ' T3 bulk-safe + undo + save-failed rollback + offline empty-KeyId refusal.
            Dim bulkSafe = TryCast(FindById(win, "bulk-safe"), Button)
            ' Without a live listener, granting a brand-new device must refuse rather than write an empty KeyId.
            win.TargetView.ListenerForTest = Nothing
            Click(bulkSafe)
            Dim offlineRefused = win.TargetView.SaveFailedVisible AndAlso
                ExternalControlStore.LoadSettings("").Controller("", "dev-1") Is Nothing
            ' With a live listener, bulk-safe persists real KeyIds via Allow and undo removes via Remove.
            Dim fakeListener As New FakeWindowListener("", win.TargetView.Catalogue)
            win.TargetView.ListenerForTest = Function() fakeListener
            Click(bulkSafe)
            Dim afterSafe = win.TargetView.Settings.Controller("", "dev-1")
            Dim persistedSafe = ExternalControlStore.LoadSettings("").Controller("", "dev-1")
            Dim bulkOk = win.TargetView.UndoVisible AndAlso afterSafe IsNot Nothing AndAlso afterSafe.HasAnyGrant() AndAlso
                persistedSafe IsNot Nothing AndAlso persistedSafe.KeyId = "key-dev-1" AndAlso
                fakeListener.Calls.Contains("allow:dev-1")
            Dim undoBtn = TryCast(FindById(win, "undo"), Button)
            Click(undoBtn)
            Dim afterUndo = win.TargetView.Settings.Controller("", "dev-1")
            Dim undoOk = Not win.TargetView.UndoVisible AndAlso (afterUndo Is Nothing OrElse Not afterUndo.HasAnyGrant()) AndAlso
                ExternalControlStore.LoadSettings("").Controller("", "dev-1") Is Nothing AndAlso
                fakeListener.Calls.Contains("remove:dev-1")
            win.TargetView.SaveForTest = Function(s) False
            Click(bulkSafe)
            Dim afterFail = win.TargetView.Settings.Controller("", "dev-1")
            Dim rollbackOk = win.TargetView.SaveFailedVisible AndAlso (afterFail Is Nothing OrElse Not afterFail.HasAnyGrant())
            win.TargetView.SaveForTest = Nothing
            SelfTest.Check("extctl:win-t3-bulk-undo-rollback", offlineRefused AndAlso bulkOk AndAlso undoOk AndAlso rollbackOk,
                           "offline=" & offlineRefused & " bulk=" & bulkOk & " undo=" & undoOk & " rollback=" & rollbackOk)

            ' Mixed row badge on all-devices when dev-1 and dev-2 differ.
            win.TargetView.PickForTest("dev-1")
            Click(bulkSafe)
            win.TargetView.PickForTest(ExternalControlTargetView.AllDevices)
            Dim hasMixed = FindById(win, "mixed") IsNot Nothing
            win.TargetView.ListenerForTest = Nothing
            SelfTest.Check("extctl:win-t3-mixed", hasMixed, "mixed=" & hasMixed)

            ' REMOTE-CONTROL 0.26 W11 / W22: bulk-all-to-all always visible, warning dialog, cancel,
            ' accept (listed + new-devices, confirm: device clamped), undo, save-failed rollback,
            ' and independent new-devices picker editing / bulk-none.
            If File.Exists(ExternalControlStore.SettingsPath()) Then File.Delete(ExternalControlStore.SettingsPath())
            win.TargetView.RefreshLive()
            Dim allToAllBtn = TryCast(FindById(win, "bulk-all-to-all"), Button)
            win.TargetView.PickForTest(ExternalControlTargetView.AllDevices)
            Dim visAll = allToAllBtn IsNot Nothing AndAlso allToAllBtn.Visibility = Visibility.Visible
            win.TargetView.PickForTest(ExternalControlTargetView.NewDevices)
            Dim visNew = allToAllBtn.Visibility = Visibility.Visible
            win.TargetView.PickForTest("dev-1")
            Dim visDev = allToAllBtn.Visibility = Visibility.Visible
            Dim seenBodyId = ""
            Dim seenBody = ""
            Dim fakeAll As New FakeWindowListener("", win.TargetView.Catalogue, {"dev-1", "dev-2"})
            win.TargetView.ListenerForTest = Function() fakeAll
            win.TargetView.ConfirmAlwaysForTest = Function(b, id)
                                                      seenBody = b
                                                      seenBodyId = id
                                                      Return False
                                                  End Function
            Click(allToAllBtn)
            Dim cancelOk = seenBodyId = "bulk-all-to-all-body" AndAlso
                seenBody.Contains(ExternalControlTexts.T("class-reads-user-data", "en")) AndAlso
                win.TargetView.Settings.Controller("", "dev-1") Is Nothing AndAlso
                win.TargetView.Settings.NewDeviceTemplate("") Is Nothing
            Dim allToAllDlg = win.TargetView.BuildAlwaysDialog(seenBody, "bulk-all-to-all-body")
            Dim dlgCancelBtn = TryCast(FindById(allToAllDlg, "cancel"), Button)
            Dim dlgThemeBad = OffPaletteBrushes(allToAllDlg, role)
            Dim dlgOk = AutomationProperties.GetAutomationId(allToAllDlg) = "always-title" AndAlso
                FindById(allToAllDlg, "bulk-all-to-all-body") IsNot Nothing AndAlso
                dlgCancelBtn IsNot Nothing AndAlso dlgCancelBtn.IsDefault AndAlso dlgCancelBtn.IsCancel AndAlso
                dlgThemeBad.Count = 0
            allToAllDlg.Close()

            win.TargetView.ConfirmAlwaysForTest = Function(b, id) True
            Click(allToAllBtn)
            Dim openFolderVerb = win.TargetView.Catalogue.First(Function(v) v.Name = "open-folder")
            Dim versionVerb = win.TargetView.Catalogue.First(Function(v) v.Name = "version")
            Dim d1After = win.TargetView.Settings.Controller("", "dev-1")
            Dim d2After = win.TargetView.Settings.Controller("", "dev-2")
            Dim tplAfter = win.TargetView.Settings.NewDeviceTemplate("")
            Dim acceptOk = fakeAll.Calls.Contains("allow-all-to-all") AndAlso
                d1After IsNot Nothing AndAlso d1After.LevelFor(versionVerb, win.TargetView.Catalogue) = RemoteControlGrantLevel.Always AndAlso
                d1After.LevelFor(openFolderVerb, win.TargetView.Catalogue) = RemoteControlGrantLevel.Ask AndAlso
                d2After IsNot Nothing AndAlso d2After.LevelFor(openFolderVerb, win.TargetView.Catalogue) = RemoteControlGrantLevel.Ask AndAlso
                tplAfter IsNot Nothing AndAlso tplAfter.LevelFor(versionVerb, win.TargetView.Catalogue) = RemoteControlGrantLevel.Always AndAlso
                tplAfter.LevelFor(openFolderVerb, win.TargetView.Catalogue) = RemoteControlGrantLevel.Ask AndAlso
                Not allToAllBtn.IsEnabled AndAlso win.TargetView.UndoVisible AndAlso
                AutomationProperties.GetName(FindById(win, "new-devices")).Contains(ExternalControlTexts.T("sum-all", "en"))

            Click(TryCast(FindById(win, "undo"), Button))
            Dim undoAllOk = win.TargetView.Settings.Controller("", "dev-1") Is Nothing AndAlso
                win.TargetView.Settings.Controller("", "dev-2") Is Nothing AndAlso
                win.TargetView.Settings.NewDeviceTemplate("") Is Nothing AndAlso
                Not win.TargetView.UndoVisible AndAlso allToAllBtn.IsEnabled

            win.TargetView.SaveForTest = Function(s) False
            Click(allToAllBtn)
            Dim failAllOk = win.TargetView.SaveFailedVisible AndAlso
                win.TargetView.Settings.Controller("", "dev-1") Is Nothing AndAlso
                win.TargetView.Settings.NewDeviceTemplate("") Is Nothing
            win.TargetView.SaveForTest = Nothing

            win.TargetView.PickForTest(ExternalControlTargetView.NewDevices)
            Dim copyDisabledOnNew = Not TryCast(FindById(win, "bulk-copy"), Button).IsEnabled
            Click(TryCast(FindById(win, "bulk-safe"), Button))
            Dim tplSafeOk = win.TargetView.Settings.NewDeviceTemplate("") IsNot Nothing AndAlso
                ExternalControlModel.SummaryBadge(win.TargetView.Settings.NewDeviceTemplate(""), win.TargetView.Catalogue) = "sum-safe"
            Click(TryCast(FindById(win, "bulk-none"), Button))
            Dim tplNoneOk = win.TargetView.Settings.NewDeviceTemplate("") Is Nothing AndAlso
                AutomationProperties.GetName(FindById(win, "new-devices")).Contains(ExternalControlTexts.T("sum-none", "en"))
            win.TargetView.ConfirmAlwaysForTest = Nothing
            win.TargetView.ListenerForTest = Nothing
            SelfTest.Check("extctl:win-t3-new-devices-and-all-to-all",
                visAll AndAlso visNew AndAlso visDev AndAlso cancelOk AndAlso dlgOk AndAlso
                acceptOk AndAlso undoAllOk AndAlso failAllOk AndAlso copyDisabledOnNew AndAlso tplSafeOk AndAlso tplNoneOk,
                "vis=" & (visAll AndAlso visNew AndAlso visDev) & " cancel=" & cancelOk & " dlg=" & dlgOk &
                " accept=" & acceptOk & " undo=" & undoAllOk & " fail=" & failAllOk &
                " copyOff=" & copyDisabledOnNew & " tplSafe=" & tplSafeOk & " tplNone=" & tplNoneOk)

            ' T4 read-only list and T5 20-line newest-first tail with no Clear button.
            Dim t4Text = String.Join(" | ", CollectNodes(expanders(2)).OfType(Of TextBlock)().Select(Function(t) t.Text))
            ' W25: one heading per class, and no line repeats the class name.
            Dim className = ExternalControlTexts.T("class-reads-user-data", "en")
            Dim t4Ok = FindAllById(expanders(2), "accepted-class.reads-user-data").Count = 1 AndAlso
                       CollectNodes(expanders(2)).OfType(Of TextBlock)().Count(Function(t) t.Text.Contains(className)) = 1 AndAlso
                       t4Text.Contains(ExternalControlTexts.T("asks-here", "en"))
            Dim t5EmptyInitially = FindById(win, "t5-empty").Visibility = Visibility.Visible
            Directory.CreateDirectory(Path.GetDirectoryName(savedLog))
            Dim sampleLines = Enumerable.Range(1, 25).Select(Function(i) "line-" & i.ToString("00")).ToArray()
            File.WriteAllLines(savedLog, sampleLines)
            win.TargetView.RefreshRecent()
            Dim recent = win.TargetView.RecentLines
            Dim noClearButton = Not CollectNodes(expanders(3)).OfType(Of Button)().Any(Function(b)
                                                                                           Return String.Equals(If(TryCast(b.Content, String), "").Trim(), "Clear", StringComparison.OrdinalIgnoreCase)
                                                                                       End Function)
            SelfTest.Check("extctl:win-t4-t5",
                           t4Ok AndAlso t5EmptyInitially AndAlso recent.Count = 20 AndAlso
                           recent(0) = "line-25" AndAlso recent(19) = "line-06" AndAlso noClearButton,
                           "t4=" & t4Ok & " empty=" & t5EmptyInitially & " count=" & recent.Count & " first=" & If(recent.Count > 0, recent(0), ""))

            ' T2 synced with consent queue.
            Dim pendingItem = ExternalControlConsent.BeginPending("Phone", "Open a folder", "Folder: C:\Data", "reads-user-data", DateTimeOffset.Now)
            win.UpdateT2()
            Dim t2Shown = win.ConsentPanel.Panel.Visibility = Visibility.Visible AndAlso
                          FindById(win, "pending.1") IsNot Nothing AndAlso
                          FindById(win, "allow.1") IsNot Nothing AndAlso
                          FindById(win, "decline.1") IsNot Nothing
            ' The one-second tick keeps the row's buttons (focus and a click in progress survive); when an older
            ' request goes, the newer one keeps its button and takes its number.
            Dim laterItem = ExternalControlConsent.BeginPending("Tablet", "Open a folder", "Folder: C:\Data", "reads-user-data", DateTimeOffset.Now)
            Dim allowBefore = FindById(win, "allow.1")
            win.UpdateT2()
            Dim laterAllow = FindById(win, "allow.2")
            Dim t2Kept = allowBefore IsNot Nothing AndAlso allowBefore Is FindById(win, "allow.1") AndAlso laterAllow IsNot Nothing
            Dim firstResolve = ExternalControlConsent.Resolve(pendingItem.Id, False)
            win.UpdateT2()
            t2Kept = t2Kept AndAlso laterAllow Is FindById(win, "allow.1") AndAlso FindById(win, "allow.2") Is Nothing
            ExternalControlConsent.Resolve(laterItem.Id, False)
            SelfTest.Check("extctl:win-t2-rows-kept", t2Kept, "kept=" & t2Kept)
            Dim secondResolve = ExternalControlConsent.Resolve(pendingItem.Id, True)
            win.UpdateT2()
            Dim t2Hidden = win.ConsentPanel.Panel.Visibility = Visibility.Collapsed
            SelfTest.Check("extctl:win-t2-sync", t2Shown AndAlso firstResolve AndAlso Not secondResolve AndAlso t2Hidden,
                           "shown=" & t2Shown & " r1=" & firstResolve & " r2=" & secondResolve & " hidden=" & t2Hidden)

            ' Consent window properties, default focus on decline, timeout math, close declines.
            Dim item2 = ExternalControlConsent.BeginPending("Phone", "Open a folder", "Folder: C:\Data", "reads-user-data", DateTimeOffset.Now)
            Dim expiredLeft = ExternalControlConsent.SecondsLeft(item2, item2.ShownAt.AddSeconds(61))
            consentWin = New ExternalControlConsentWindow(item2, "en", role)
            Dim consentAllow = TryCast(FindById(consentWin, "allow"), Button)
            Dim consentDecline = TryCast(FindById(consentWin, "decline"), Button)
            Dim consentOk = Not consentWin.ShowActivated AndAlso consentWin.Topmost AndAlso Not consentWin.ShowInTaskbar AndAlso
                            AutomationProperties.GetAutomationId(consentWin) = "prompt-title" AndAlso
                            FindById(consentWin, "prompt-kind") IsNot Nothing AndAlso
                            FindById(consentWin, "prompt-countdown") IsNot Nothing AndAlso
                            consentAllow IsNot Nothing AndAlso consentDecline IsNot Nothing AndAlso
                            consentDecline.IsDefault AndAlso consentDecline.IsCancel AndAlso Not consentAllow.IsDefault AndAlso
                            expiredLeft = 0
            Dim consentThemeBad = OffPaletteBrushes(consentWin, role)
            consentWin.Close()
            consentWin = Nothing
            Dim closedDeclined = item2.Answer.Task.IsCompleted AndAlso Not item2.Answer.Task.Result
            SelfTest.Check("extctl:win-consent-window", consentOk AndAlso closedDeclined,
                           "ok=" & consentOk & " closedDeclined=" & closedDeclined & " expiredLeft=" & expiredLeft)

            ' Always-raise dialog default focus on cancel.
            alwaysWin = win.TargetView.BuildAlwaysDialog("Body", "always-body")
            Dim alwaysBtn = TryCast(FindById(alwaysWin, "always"), Button)
            Dim cancelBtn = TryCast(FindById(alwaysWin, "cancel"), Button)
            Dim alwaysThemeBad = OffPaletteBrushes(alwaysWin, role)
            SelfTest.Check("extctl:win-always-dialog",
                           AutomationProperties.GetAutomationId(alwaysWin) = "always-title" AndAlso
                           FindById(alwaysWin, "always-body") IsNot Nothing AndAlso
                           alwaysBtn IsNot Nothing AndAlso cancelBtn IsNot Nothing AndAlso
                           cancelBtn.IsDefault AndAlso cancelBtn.IsCancel AndAlso Not alwaysBtn.IsDefault,
                           alwaysWin.Title)

            ' ThemePalette-only brushes across all three windows.
            Dim winThemeBad = OffPaletteBrushes(win, role).Concat(consentThemeBad).Concat(alwaysThemeBad).ToList()
            SelfTest.Check("extctl:win-theme", winThemeBad.Count = 0, String.Join("; ", winThemeBad.Take(5)))

            RunController(scratch, role)
        Finally
            If consentWin IsNot Nothing Then consentWin.Close()
            If alwaysWin IsNot Nothing Then alwaysWin.Close()
            If win IsNot Nothing Then win.Close()
            If win2 IsNot Nothing Then win2.Close()
            If win3 IsNot Nothing Then win3.Close()
            If win4 IsNot Nothing Then win4.Close()
            For Each p In ExternalControlConsent.Pending()
                ExternalControlConsent.Resolve(p.Id, False)
            Next
            ExternalControlModel.TakeUndo()
            ExchangeCommands.SetTakesCommands(False)
            If File.Exists(savedLog) Then File.Delete(savedLog)
            If File.Exists(ExternalControlStore.SettingsPath()) Then File.Delete(ExternalControlStore.SettingsPath())
        End Try
    End Sub

    ' SelfTest for C1-C3 controller view, connected-to host parsing, AutomationIds, high-risk
    ' confirmation, C3 history, show --page external-control and menu entry/retirement (FILEDO-0791).
    Private Sub RunController(scratch As String, role As Func(Of String, Brush))
        Dim storeDir = Path.Combine(scratch, "extctl-ctrl")
        Directory.CreateDirectory(storeDir)
        Dim store As New SettingsStore(storeDir, "SELFTEST-PC")
        Dim confirmDlg As Window = Nothing
        Dim restartDlg As Window = Nothing
        Dim cmdWin As CommanderWindow = Nothing
        Try
            ' 1. connected-to host-without-port parsing (IPv4, DNS, IPv6) and rule 29 guards.
            Dim ipv4Ok = ExternalControlControllerView.ExtractServerHost("192.168.1.10:9443") = "192.168.1.10" AndAlso
                         ExternalControlControllerView.ExtractServerHost("192.168.1.10") = "192.168.1.10"
            Dim dnsOk = ExternalControlControllerView.ExtractServerHost("exchange.example.net:9443") = "exchange.example.net" AndAlso
                        ExternalControlControllerView.ExtractServerHost("exchange.example.net") = "exchange.example.net"
            Dim ipv6Ok = ExternalControlControllerView.ExtractServerHost("[2001:db8::1]:9443") = "2001:db8::1" AndAlso
                         ExternalControlControllerView.ExtractServerHost("[::1]:8443") = "::1" AndAlso
                         ExternalControlControllerView.ExtractServerHost("[::1]") = "::1" AndAlso
                         ExternalControlControllerView.ExtractServerHost("2001:db8::1") = "2001:db8::1"
            Dim lineOn = ExternalControlControllerView.FormatConnectedTo("{""connected"":true,""server"":""[2001:db8::1]:9443"",""since"":"""",""functions"":""commands""}", "en", True)
            Dim lineOff = ExternalControlControllerView.FormatConnectedTo("{""connected"":false,""server"":""exchange.example.net:9443""}", "en", True)
            Dim lineUnknown = ExternalControlControllerView.FormatConnectedTo("{""server"":""exchange.example.net:9443""}", "en", True)
            Dim stateLine = ExternalControlControllerView.BuildStateLine("{""version"":""2.0""}", "{""connected"":true,""server"":""exchange.example.net:9443""}", "{""battery"":85,""volume"":40}", "en")
            SelfTest.Check("extctl:ctrl-connected-to",
                           ipv4Ok AndAlso dnsOk AndAlso ipv6Ok AndAlso
                           lineOn = "Connected to 2001:db8::1" AndAlso
                           Not lineOn.Contains("9443") AndAlso Not lineOn.Contains("["c) AndAlso
                           lineOff = "" AndAlso lineUnknown = "" AndAlso
                           stateLine.Contains("Connected to exchange.example.net") AndAlso
                           Not stateLine.Contains("9443") AndAlso stateLine.Contains("85%"),
                           stateLine)

            ' 2. C1 empty state, picker ordering (unreachable last & disabled), presence, transport, remembered pick.
            Dim ctrl As New ExternalControlControllerView("en", role, store, hasAccount:=Function() True)
            Dim emptyOk = FindById(ctrl.Panel, "c1-empty").Visibility = Visibility.Visible
            Dim tOnline As New ControllerTarget() With {.DeviceId = "srv-1", .Name = "Alpha", .Product = "streamsplayer-windows", .Transport = RemoteControlTransportKind.Server, .IsOnline = True, .CanReach = True}
            Dim tDrive As New ControllerTarget() With {.DeviceId = "gd-1", .Name = "Beta", .Product = "fms-android", .Transport = RemoteControlTransportKind.Drive, .IsOnline = False, .LastSeen = "10:00", .CanReach = True}
            Dim tDead As New ControllerTarget() With {.DeviceId = "dead-1", .Name = "Aardvark", .Product = "cyrflip-windows", .Transport = RemoteControlTransportKind.Server, .IsOnline = False, .CanReach = False}
            ctrl.ApplyTargetsForTest({tDead, tDrive, tOnline})
            Dim picker = TryCast(FindById(ctrl.Panel, "c1-picker"), ComboBox)
            Dim pItems = picker.Items.OfType(Of ComboBoxItem)().ToList()
            Dim pIds = pItems.Select(Function(i) AutomationProperties.GetAutomationId(i)).ToList()
            Dim pNames = pItems.Select(Function(i) AutomationProperties.GetName(i)).ToList()
            ctrl.SelectDevice("gd-1")
            Dim remembered = store.PcPart.GetString(ExternalControlControllerView.LastTargetKey, "")
            SelfTest.Check("extctl:ctrl-c1-picker",
                           emptyOk AndAlso
                           pIds.SequenceEqual({"device.1", "device.2", "device.3"}) AndAlso
                           pItems(0).IsEnabled AndAlso pItems(1).IsEnabled AndAlso Not pItems(2).IsEnabled AndAlso
                           pNames(0).Contains(ExternalControlTexts.T("online", "en")) AndAlso
                           pNames(0).Contains(ExternalControlTexts.T("transport-server", "en")) AndAlso
                           pNames(1).Contains("Offline since") AndAlso
                           pNames(1).Contains(ExternalControlTexts.T("transport-via-gd", "en")) AndAlso
                           remembered = "gd-1",
                           String.Join(",", pIds) & " remembered=" & remembered)

            ' 3. C2 fixed group order, omitted base/reading verbs, conditional cancels, fallback last, not-allowed-there.
            Dim fullCommands As New List(Of ControllerCommand) From {
                New ControllerCommand() With {.Name = "commands", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "version", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "status", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "exchange status", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device status", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device volume-get", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "custom-fallback", .Summary = "Does something extra. More text.", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "show", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device exec", .Risk = ExchangeKitCommandRisk.RunsCode, .IsAllowed = True, .Args = {New ControllerArg() With {.Name = "command", .Kind = "string", .Required = True}}},
                New ControllerCommand() With {.Name = "schedule list", .Risk = ExchangeKitCommandRisk.ReadsUserData, .IsAllowed = True},
                New ControllerCommand() With {.Name = "schedule run", .Risk = ExchangeKitCommandRisk.WritesUserData, .IsAllowed = True, .Args = {New ControllerArg() With {.Name = "id", .Required = True}}},
                New ControllerCommand() With {.Name = "share list", .Risk = ExchangeKitCommandRisk.ReadsUserData, .IsAllowed = True},
                New ControllerCommand() With {.Name = "share remove", .Risk = ExchangeKitCommandRisk.LeavesMachine, .IsAllowed = True, .Args = {New ControllerArg() With {.Name = "name", .Required = True}}},
                New ControllerCommand() With {.Name = "broadcast list", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "broadcast stop", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True, .Args = {New ControllerArg() With {.Name = "id", .Required = True}}},
                New ControllerCommand() With {.Name = "device notify", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True, .Args = {New ControllerArg() With {.Name = "text", .Required = True}, New ControllerArg() With {.Name = "title", .Required = False}}},
                New ControllerCommand() With {.Name = "device ask-cancel", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device power-cancel", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device restart", .Risk = ExchangeKitCommandRisk.DevicePower, .IsAllowed = True, .RemoteReturns = "after-sign-in"},
                New ControllerCommand() With {.Name = "device brightness-set", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device volume-set", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device media-control", .Risk = ExchangeKitCommandRisk.Safe, .IsAllowed = True},
                New ControllerCommand() With {.Name = "device shutdown", .Risk = ExchangeKitCommandRisk.DevicePower, .IsAllowed = False}
            }
            Dim grouped = ExternalControlControllerView.GroupCommands(fullCommands, showPowerCancel:=False, showAskCancel:=False)
            Dim groupOrderActual = grouped.Select(Function(g) g.Item1).ToList()
            Dim expectedOrder = New String() {"g-sound", "g-screen", "g-power", "g-find", ExternalControlControllerView.GroupProgram, "g-broadcasts", "g-shares", "g-schedule", "g-terminal", ExternalControlControllerView.GroupNotAllowed}
            Dim progGroup = grouped.First(Function(g) g.Item1 = ExternalControlControllerView.GroupProgram).Item2
            Dim groupedPower = ExternalControlControllerView.GroupCommands(fullCommands, showPowerCancel:=True, showAskCancel:=True)
            Dim powerVerbs = groupedPower.First(Function(g) g.Item1 = "g-power").Item2.Select(Function(c) c.Name).ToList()
            Dim allAllowedVerbs = grouped.Where(Function(g) g.Item1 <> ExternalControlControllerView.GroupNotAllowed).SelectMany(Function(g) g.Item2).Select(Function(c) c.Name).ToList()
            Dim noOmitted = Not {"commands", "version", "status", "exchange status", "device status", "device volume-get", "device power-cancel", "device ask-cancel", "broadcast stop", "share remove", "schedule run"}.Any(Function(v) allAllowedVerbs.Contains(v))
            SelfTest.Check("extctl:ctrl-c2-grouping",
                           groupOrderActual.SequenceEqual(expectedOrder) AndAlso
                           noOmitted AndAlso
                           progGroup.Last().Name = "custom-fallback" AndAlso
                           powerVerbs.Count = 2 AndAlso powerVerbs(0) = "device power-cancel" AndAlso
                           grouped.Last().Item2.Select(Function(c) c.Name).SequenceEqual({"device shutdown"}),
                           String.Join(",", groupOrderActual))

            ' 4. Section 3 AutomationIds, inline form (".." + "more" + arg.<verb>.<arg>), target program heading, disabled not-allowed-there.
            ctrl.SelectDevice("srv-1")
            ctrl.ApplyCommandsForTest(fullCommands)
            Dim notifyBtn = TryCast(FindById(ctrl.Panel, "do.device-notify"), Button)
            Click(notifyBtn)
            Dim ctrlIds = AllIds(ctrl.Panel)
            Dim neededCtrlIds As String() = {
                "c1", "c1-empty", "c2", "c3", "c3-empty",
                "g-sound", "g-screen", "g-power", "g-find", "g-broadcasts", "g-shares", "g-schedule", "g-terminal", "not-allowed-there",
                "do.device-media-control.next", "do.device-volume-set", "do.device-volume-set.mute",
                "do.device-brightness-set", "do.device-restart", "do.device-notify", "do.device-exec", "do.device-shutdown",
                "arg.device-notify.text", "arg.device-notify.title", "more", "answer.device-notify", "answer.device-restart"
            }
            Dim missingCtrlIds = neededCtrlIds.Where(Function(id) Not ctrlIds.Contains(id)).ToList()
            Dim shutdownBtn = TryCast(FindById(ctrl.Panel, "do.device-shutdown"), Button)
            Dim allTexts = String.Join(" | ", CollectNodes(ctrl.Panel).OfType(Of TextBlock)().Select(Function(t) t.Text))
            Dim targetHeadingPresent = allTexts.Contains("StreamsPlayer")
            Dim listRows = ExternalControlControllerView.ParseListRows("{""broadcasts"":[{""id"":""b1"",""title"":""Radio""}]}")
            SelfTest.Check("extctl:ctrl-c2-ids",
                           missingCtrlIds.Count = 0 AndAlso
                           notifyBtn IsNot Nothing AndAlso CStr(notifyBtn.Content).EndsWith("..", StringComparison.Ordinal) AndAlso
                           shutdownBtn IsNot Nothing AndAlso Not shutdownBtn.IsEnabled AndAlso
                           targetHeadingPresent AndAlso
                           listRows.Count = 1 AndAlso listRows(0).Id = "b1",
                           "missing=[" & String.Join(",", missingCtrlIds) & "]")

            ' 5. High-risk confirmation dialog (send-title-named, controller class keys, send-restart-after-sign-in, cancel focused).
            Dim execCmd = fullCommands.First(Function(c) c.Name = "device exec")
            Dim restartCmd = fullCommands.First(Function(c) c.Name = "device restart")
            confirmDlg = ctrl.BuildSendConfirmDialog(execCmd, "Alpha")
            Dim sendBtn = TryCast(FindById(confirmDlg, "send"), Button)
            Dim cancelBtn = TryCast(FindById(confirmDlg, "cancel"), Button)
            restartDlg = ctrl.BuildSendConfirmDialog(restartCmd, "Alpha")
            Dim confirmOk = Not ExternalControlControllerView.NeedsSendConfirm(ExchangeKitCommandRisk.Safe) AndAlso
                            Not ExternalControlControllerView.NeedsSendConfirm(ExchangeKitCommandRisk.ReadsUserData) AndAlso
                            ExternalControlControllerView.NeedsSendConfirm(ExchangeKitCommandRisk.WritesUserData) AndAlso
                            ExternalControlControllerView.NeedsSendConfirm(ExchangeKitCommandRisk.LeavesMachine) AndAlso
                            ExternalControlControllerView.NeedsSendConfirm(ExchangeKitCommandRisk.DevicePower) AndAlso
                            ExternalControlControllerView.NeedsSendConfirm(ExchangeKitCommandRisk.RunsCode) AndAlso
                            ExternalControlControllerView.SendConfirmClassKey(ExchangeKitCommandRisk.WritesUserData) = "class-writes-user-data" AndAlso
                            ExternalControlControllerView.SendConfirmClassKey(ExchangeKitCommandRisk.LeavesMachine) = "send-class-leaves-machine" AndAlso
                            ExternalControlControllerView.SendConfirmClassKey(ExchangeKitCommandRisk.DevicePower) = "send-class-device-power" AndAlso
                            ExternalControlControllerView.SendConfirmClassKey(ExchangeKitCommandRisk.RunsCode) = "send-class-runs-code" AndAlso
                            AutomationProperties.GetAutomationId(confirmDlg) = "send-title-named" AndAlso
                            FindById(confirmDlg, "send-class-runs-code") IsNot Nothing AndAlso
                            FindById(confirmDlg, "send-restart-after-sign-in") Is Nothing AndAlso
                            sendBtn IsNot Nothing AndAlso cancelBtn IsNot Nothing AndAlso
                            cancelBtn.IsDefault AndAlso cancelBtn.IsCancel AndAlso Not sendBtn.IsDefault AndAlso
                            FindById(restartDlg, "send-class-device-power") IsNot Nothing AndAlso
                            FindById(restartDlg, "send-restart-after-sign-in") IsNot Nothing
            SelfTest.Check("extctl:ctrl-c2-confirm", confirmOk, confirmDlg.Title)

            ' 6. C3 collapsed by default, c3-empty, newest-first without argument values, waiting-gd line.
            Dim c3Expander = ctrl.Panel.Children.OfType(Of Expander)().Last()
            Dim c3EmptyInitially = Not c3Expander.IsExpanded AndAlso FindById(ctrl.Panel, "c3-empty").Visibility = Visibility.Visible
            ctrl.SelectDevice("gd-1")
            ctrl.ApplyCommandsForTest(fullCommands)
            Dim pendingCall As New TaskCompletionSource(Of ControllerCallResult)()
            ctrl.SendForTest = Function(t, c, a) pendingCall.Task
            ctrl.ExecuteCommandAsync(fullCommands.First(Function(c) c.Name = "device notify"), "{""text"":""SECRET-ARG""}", "g-find")
            Dim waitingGdText = TryCast(FindById(ctrl.Panel, "answer.device-notify"), TextBlock)?.Text
            Dim waitingGdOk = waitingGdText IsNot Nothing AndAlso waitingGdText.Contains("GD")
            pendingCall.SetResult(New ControllerCallResult() With {.Status = ExchangeKitCommandStatus.Done, .ExitCode = 0, .DataJson = "{}"})
            Dim c3Recorded = ctrl.SentHistory.Count = 1 AndAlso ctrl.SentHistory(0).Contains("Beta") AndAlso
                             Not ctrl.SentHistory(0).Contains("SECRET-ARG")
            ctrl.SendForTest = Nothing
            SelfTest.Check("extctl:ctrl-c3-history", c3EmptyInitially AndAlso waitingGdOk AndAlso c3Recorded,
                           "empty=" & c3EmptyInitially & " gd=" & waitingGdOk & " count=" & ctrl.SentHistory.Count)

            ' 7. Entry points: show --page external-control, External control menu item, retired drive toggle.
            Dim pOk = Program.ParseShowPage({"show", "--page", "external-control"})
            Dim pSettings = Program.ParseShowPage({"show", "--settings", storeDir, "--page", "external-control"})
            Dim pBadPage = Program.ParseShowPage({"show", "--page", "nope"})
            Dim pMissing = Program.ParseShowPage({"show", "--page"})
            Dim pUnknown = Program.ParseShowPage({"show", "--bogus"})
            Dim pNormal = Program.ParseShowPage({"C:\"})
            cmdWin = New CommanderWindow(store)
            Dim extMenu = cmdWin.ExternalControlMenuItem()
            Dim hasRetiredToggle = cmdWin.ExchangeMenuItems(cmdWin.LeftHost).OfType(Of MenuItem)().Any(Function(m) m.IsCheckable)
            Dim hasExtMenu = cmdWin.ExchangeMenuItems(cmdWin.LeftHost).OfType(Of MenuItem)().Any(Function(m) AutomationProperties.GetAutomationId(m) = "open-external-control")
            SelfTest.Check("extctl:entry-show-page",
                           pOk.Handled AndAlso pOk.ExitCode = 0 AndAlso pOk.Page = "external-control" AndAlso
                           pSettings.Handled AndAlso pSettings.ExitCode = 0 AndAlso
                           pBadPage.Handled AndAlso pBadPage.ExitCode = 10 AndAlso
                           pMissing.Handled AndAlso pMissing.ExitCode = 10 AndAlso
                           pUnknown.Handled AndAlso pUnknown.ExitCode = 10 AndAlso
                           Not pNormal.Handled AndAlso
                           CStr(extMenu.Header) = ExternalControlTexts.T("name", cmdWin.LanguageCode) AndAlso
                           hasExtMenu AndAlso Not hasRetiredToggle,
                           "ok=" & pOk.ExitCode & " bad=" & pBadPage.ExitCode & " extMenu=" & hasExtMenu & " toggle=" & hasRetiredToggle)

            ' 8. ThemePalette-only brushes on controller view and send confirmation dialogs.
            Dim themeBad = OffPaletteBrushes(ctrl.Panel, role).Concat(OffPaletteBrushes(confirmDlg, role)).Concat(OffPaletteBrushes(restartDlg, role)).ToList()
            SelfTest.Check("extctl:ctrl-theme", themeBad.Count = 0, String.Join("; ", themeBad.Take(5)))
        Finally
            If confirmDlg IsNot Nothing Then confirmDlg.Close()
            If restartDlg IsNot Nothing Then restartDlg.Close()
            If cmdWin IsNot Nothing Then cmdWin.Close()
        End Try
    End Sub

End Module
