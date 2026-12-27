Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Runtime.InteropServices.ComTypes
Imports System.Text
Imports System.Windows.Automation
Imports System.Windows.Controls.Primitives

' The keys of milestone 3 (FILEDO-0437): a shortcut, the .bak copies and the hidden attribute through
' FileDO, Everything, Notepad++, the menu of bars, the bar buttons on Ctrl+Alt+F1..F12, the keys the
' bar buttons carry and one action for every user command, so each of them can hold a key.
Partial Public NotInheritable Class CommanderWindow

    ' Helper program settings (FILEDO-0438): compare and Everything are per-PC paths; consoles travel in SharedPart.
    Public Const CompareHelperSetting As String = "helpers.compare"
    Public Const EverythingSetting As String = "helpers.everything"
    Public Const ConsoleHelperSetting As String = "helpers.console"
    Public Const PowerShellHelperSetting As String = "helpers.powershell"
    Private Const ButtonKeyPrefix As String = "button.key."

    ' Test seams: how a planned run starts, how a program starts, how a menu opens, where a helper is.
    Friend Property KeyRunPlan As Action(Of Func(Of RunPlan))
    Friend Property KeyLauncher As IProgramLauncher = New ProcessLauncher()
    Friend Property KeyShowMenu As Action(Of ContextMenu)
    Friend Property KeyHelper As Func(Of String, String)

    Private Sub AttachM3KeyActions()
        KeyRunPlan = Sub(build) RunPlanned(build)
        KeyShowMenu = AddressOf OpenKeyMenu
        KeyHelper = AddressOf InstalledHelper
        Attach("file.shortcut", Sub(c) MakeShortcuts(c))
        Attach("files.bak", Sub(c) MakeBakCopies(c))
        Attach("files.multiRename", Sub(c) OpenMultiRename(c))
        Attach("files.hiddenToggle", Sub(c) ToggleHidden(c))
        Attach("find.everything", Sub(c) SearchInEverything(c))
        Attach("file.notepad", Sub(c) OpenInNotepad(c))
        Attach("bar.menu", Sub(c) ShowBarMenu())
        For n = 1 To 12
            Dim number = n
            Attach("bar.pinned." & n.ToString(Globalization.CultureInfo.InvariantCulture), Sub(c) RunBarNumber(number))
        Next
    End Sub

    ' ---- keys made from the bars and user commands ------------------------------------------------

    ' Called whenever the bars are drawn anew. A button's key runs the button whichever bar is shown; the
    ' first bar that names a key keeps it; a key that would steal typing is left out.
    Friend Sub RegisterBarKeys()
        Dim commands As New List(Of CommanderAction)()
        For Each entry In BarSet.UserCommands
            Dim command = entry
            commands.Add(New CommanderAction(TcKeys.UserCommandPrefix & command.Id, 1, ActionTarget.Panel, ActionRuns.OtherProgram) With {
                .Title = Function(lang) command.DisplayName(lang),
                .Handler = Sub(c) RunUserCommand(command, c)})
        Next
        Actions.Replace(TcKeys.UserCommandPrefix, commands)
        Bindings.Buttons.Clear()
        Dim made As New List(Of CommanderAction)()
        For Each bar In BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot)
            AddBarKeys(bar.Items, made)
        Next
        Actions.Replace(ButtonKeyPrefix, made)
    End Sub

    Private Sub AddBarKeys(items As IEnumerable(Of BarItem), made As List(Of CommanderAction))
        For Each entry In items
            If entry.Type = BarItemType.Separator Then Continue For
            Dim item = entry
            Dim chord = item.Chord
            If chord IsNot Nothing AndAlso Not ChordRules.StealsTyping(chord) AndAlso Not Bindings.Buttons.ContainsKey(chord.Text) Then
                ' A plain action button gives its key to the action itself, so menus show it too.
                If item.Type = BarItemType.Button AndAlso item.Run IsNot Nothing AndAlso item.Run.Kind = ButtonKind.Action AndAlso
                   item.Run.RunMode = ButtonRunMode.Start AndAlso Actions.Find(item.Run.Target) IsNot Nothing Then
                    Bindings.Buttons(chord.Text) = item.Run.Target
                Else
                    Dim id = ButtonKeyPrefix & chord.Text
                    made.Add(New CommanderAction(id, 1, ActionTarget.Panel, ActionRuns.Commander) With {
                        .Hidden = True,
                        .Title = Function(lang) item.DisplayName(lang),
                        .Handler = Sub(c) PressBarItem(item)})
                    Bindings.Buttons(chord.Text) = id
                End If
            End If
            If item.Type = BarItemType.SubBar Then AddBarKeys(item.Items, made)
        Next
    End Sub

    Private Sub PressBarItem(item As BarItem)
        If item.Type = BarItemType.SubBar Then
            KeyShowMenu.Invoke(BuildSubBarMenu(item))
        Else
            RunBarButton(item.Run, item.DisplayName(LanguageCode))
        End If
    End Sub

    ' Ctrl+Alt+F<n>: the n-th button of the bar in the top row, separators not counted.
    Private Sub RunBarNumber(number As Integer)
        Dim bar = CurrentTopBar()
        Dim buttons = If(bar Is Nothing, New List(Of BarItem)(),
                         CommandBar.Visible(bar.Items, Function(id) BarActionAvailableForBar(bar, id)).Where(Function(i) i.Type <> BarItemType.Separator).ToList())
        If number > buttons.Count Then
            ShowNote(ActiveHost, TF("keys.noBarButton", number))
            Return
        End If
        PressBarItem(buttons(number - 1))
    End Sub

    Friend Function BuildBarMenu() As ContextMenu
        Dim menu As New ContextMenu()
        AutomationProperties.SetName(menu, ActionTexts.ActionName("bar.menu", LanguageCode))
        If BarSet IsNot Nothing Then
            Dim barGlyph = MenuGlyphs.ForRole("bar.entry")
            Dim barEntries As New List(Of MenuItem)()
            For Each bar In BarSet.Bars.OrderBy(Function(b) b.Place).ThenBy(Function(b) b.Slot)
                Dim title = bar.DisplayName(LanguageCode)
                Dim entry As New MenuItem() With {.Header = title.Replace("_", "__"), .Tag = bar}
                SetMenuIcon(entry, barGlyph)
                AddSubBarItems(entry.Items, bar.Items, title)
                barEntries.Add(entry)
            Next
            MenuGrouping.AddPartitioned(menu.Items, barEntries, LanguageCode, CommanderText.T("menu.group.bars", LanguageCode), MenuItemBudget(), MenuIconFactory(MenuGlyphs.ForGroup("menu.group.bars")))
        End If
        Return menu
    End Function

    Private Sub ShowBarMenu()
        Dim menu = BuildBarMenu()
        If menu.Items.Count = 0 Then
            ShowNote(ActiveHost, TT("keys.noBars"))
            Return
        End If
        KeyShowMenu.Invoke(menu)
    End Sub

    Private Sub OpenKeyMenu(menu As ContextMenu)
        menu.PlacementTarget = ActiveHost.View.List
        menu.Placement = PlacementMode.Center
        menu.IsOpen = True
        Dispatcher.BeginInvoke(Sub() TryCast(menu.Items.OfType(Of MenuItem)().FirstOrDefault(), MenuItem)?.Focus(),
                               System.Windows.Threading.DispatcherPriority.Input)
    End Sub

    ' ---- through FileDO ----------------------------------------------------------------------------

    Private Sub MakeBakCopies(c As ActionContext)
        If c.Items.Count = 0 Then Return
        Dim paths = c.Paths
        KeyRunPlan.Invoke(Function() RunPlanner.Bak(paths))
    End Sub

    ' Hidden goes off when every selected item has it, else on.
    Private Sub ToggleHidden(c As ActionContext)
        If c.Items.Count = 0 Then Return
        Dim paths = c.Paths
        Dim change = If(c.Items.All(Function(i) (i.Attributes And FileAttributes.Hidden) <> 0), "-h", "+h")
        KeyRunPlan.Invoke(Function() RunPlanner.Attributes(paths, {change}, False))
    End Sub

    ' ---- other programs ----------------------------------------------------------------------------

    Friend Function InstalledHelper(id As String) As String
        If id = "helper.everything" Then
            Dim chosen = _store.PcPart.GetString(EverythingSetting)
            If Not String.IsNullOrEmpty(chosen) AndAlso File.Exists(chosen) Then Return chosen
        ElseIf id = "helper.bcompare" Then
            Dim chosen = _store.PcPart.GetString(CompareHelperSetting)
            If Not String.IsNullOrEmpty(chosen) AndAlso File.Exists(chosen) Then Return chosen
        End If
        Return HelperPrograms.Found().FirstOrDefault(Function(h) h.Id = id)?.Program
    End Function

    ' Shift+F7: a name search in Everything, in the panel's folder, with what the filter holds.
    Private Sub SearchInEverything(c As ActionContext)
        Dim info = HelperStart("helper.everything", "Everything")
        If info Is Nothing Then Return
        If Directory.Exists(c.Folder) Then
            info.ArgumentList.Add("-path")
            info.ArgumentList.Add(c.Folder)
        End If
        Dim typed = If(c.Host, ActiveHost).View.NameFilter
        If typed.Length > 0 Then
            info.ArgumentList.Add("-search")
            info.ArgumentList.Add(typed)
        End If
        StartHelper(info, "Everything")
    End Sub

    Private Sub OpenInNotepad(c As ActionContext)
        Dim info = HelperStart("helper.notepadpp", "Notepad++")
        If info Is Nothing Then Return
        Const maxCmdChars As Integer = 30000
        Dim totalChars As Integer = info.FileName.Length + 4
        For Each selected In c.Paths.Where(Function(p) File.Exists(p))
            Dim needed = selected.Length + 3
            If info.ArgumentList.Count > 0 AndAlso totalChars + needed > maxCmdChars Then Exit For
            info.ArgumentList.Add(selected)
            totalChars += needed
        Next
        StartHelper(info, "Notepad++")
    End Sub

    Private Function HelperStart(id As String, name As String) As ProcessStartInfo
        Dim exe = KeyHelper.Invoke(id)
        If exe Is Nothing Then
            ShowNote(ActiveHost, TF("keys.noProgram", name))
            Return Nothing
        End If
        Return New ProcessStartInfo(exe) With {.UseShellExecute = False}
    End Function

    Private Sub StartHelper(info As ProcessStartInfo, name As String)
        Try
            KeyLauncher.Start(info)?.Dispose()
        Catch
            ShowNote(ActiveHost, TF("bars.failed", name))
        End Try
    End Sub

    ' ---- shortcuts ---------------------------------------------------------------------------------

    ' F9 / Ctrl+Shift+F5: a shortcut to each selected item in the other panel's folder; a taken name
    ' gets a number, nothing is replaced.
    Private Sub MakeShortcuts(c As ActionContext)
        If c.Items.Count = 0 Then Return
        Dim destination = If(c.OtherHost, OtherHost).View.Folder
        If Not Directory.Exists(destination) Then
            ShowNote(ActiveHost, TT("keys.shortcutNoFolder"))
            Return
        End If
        Dim made = 0
        Try
            For Each selected In c.Paths
                Dim isFolder = Directory.Exists(selected)
                If Not isFolder AndAlso Not File.Exists(selected) Then Continue For
                Dim stem = If(isFolder, Path.GetFileName(selected.TrimEnd("\"c)), Path.GetFileNameWithoutExtension(selected))
                If stem.Length = 0 Then stem = Path.GetFileName(selected)
                Dim link = Path.Combine(destination, stem & ".lnk")
                Dim n = 2
                While File.Exists(link) OrElse Directory.Exists(link)
                    link = Path.Combine(destination, stem & " (" & n.ToString(Globalization.CultureInfo.InvariantCulture) & ").lnk")
                    n += 1
                End While
                ShellShortcut.Create(link, selected)
                made += 1
            Next
        Catch ex As Exception
            ShowNote(ActiveHost, TF("run.failed", TT("keys.shortcut"), ex.Message))
            Return
        End Try
        ShowNote(ActiveHost, TF("keys.shortcutsMade", made, destination))
        If c.OtherHost IsNot Nothing Then c.OtherHost.Reread()
    End Sub
End Class

' A Windows shortcut file, written and read with the wide-character shell interface.
Friend Module ShellShortcut

    Friend NotInheritable Class ShortcutInfo
        Public Property Target As String = ""
        Public Property Arguments As String = ""
        Public Property WorkingFolder As String = ""
        Public Property IconLocation As String = ""
        Public Property IconIndex As Integer
    End Class

    Private Const SLGP_RAWPATH As UInteger = 4UI

    Friend Sub Create(linkFile As String, target As String, Optional arguments As String = "",
                      Optional workingDir As String = "", Optional iconLocation As String = "",
                      Optional iconIndex As Integer = 0)
        Dim made As Object = New ShellLinkObject()
        Try
            Dim link = DirectCast(made, IShellLinkW)
            link.SetPath(target)
            link.SetWorkingDirectory(If(String.IsNullOrWhiteSpace(workingDir), If(Path.GetDirectoryName(target), ""), workingDir))
            If Not String.IsNullOrEmpty(arguments) Then link.SetArguments(arguments)
            If Not String.IsNullOrEmpty(iconLocation) Then link.SetIconLocation(iconLocation, iconIndex)
            DirectCast(made, IPersistFile).Save(linkFile, True)
        Finally
            Marshal.FinalReleaseComObject(made)
        End Try
    End Sub

    Friend Function TargetOf(linkFile As String) As String
        Dim made As Object = New ShellLinkObject()
        Try
            DirectCast(made, IPersistFile).Load(linkFile, 0)
            Dim buffer As New StringBuilder(1024)
            DirectCast(made, IShellLinkW).GetPath(buffer, buffer.Capacity, IntPtr.Zero, 0UI)
            Return buffer.ToString()
        Finally
            Marshal.FinalReleaseComObject(made)
        End Try
    End Function

    Friend Function ReadDetails(linkFile As String) As ShortcutInfo
        Dim made As Object = Nothing
        Try
            made = New ShellLinkObject()
            DirectCast(made, IPersistFile).Load(linkFile, 0)
            Dim link = DirectCast(made, IShellLinkW)
            Dim pathBuf As New StringBuilder(1024)
            link.GetPath(pathBuf, pathBuf.Capacity, IntPtr.Zero, 0UI)
            If pathBuf.Length = 0 Then link.GetPath(pathBuf, pathBuf.Capacity, IntPtr.Zero, SLGP_RAWPATH)
            Dim argBuf As New StringBuilder(1024)
            link.GetArguments(argBuf, argBuf.Capacity)
            Dim dirBuf As New StringBuilder(1024)
            link.GetWorkingDirectory(dirBuf, dirBuf.Capacity)
            Dim iconBuf As New StringBuilder(1024)
            Dim iconIndex = 0
            link.GetIconLocation(iconBuf, iconBuf.Capacity, iconIndex)
            Return New ShortcutInfo() With {
                .Target = pathBuf.ToString(),
                .Arguments = argBuf.ToString(),
                .WorkingFolder = dirBuf.ToString(),
                .IconLocation = iconBuf.ToString(),
                .IconIndex = iconIndex}
        Catch
            Return Nothing
        Finally
            If made IsNot Nothing Then
                Try
                    Marshal.FinalReleaseComObject(made)
                Catch
                End Try
            End If
        End Try
    End Function

    <ComImport, Guid("00021401-0000-0000-C000-000000000046")>
    Private Class ShellLinkObject
    End Class

    <ComImport, Guid("000214F9-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IShellLinkW
        Sub GetPath(<Out, MarshalAs(UnmanagedType.LPWStr)> file As StringBuilder, size As Integer, findData As IntPtr, flags As UInteger)
        Sub GetIDList(ByRef list As IntPtr)
        Sub SetIDList(list As IntPtr)
        Sub GetDescription(<Out, MarshalAs(UnmanagedType.LPWStr)> name As StringBuilder, size As Integer)
        Sub SetDescription(<MarshalAs(UnmanagedType.LPWStr)> name As String)
        Sub GetWorkingDirectory(<Out, MarshalAs(UnmanagedType.LPWStr)> folder As StringBuilder, size As Integer)
        Sub SetWorkingDirectory(<MarshalAs(UnmanagedType.LPWStr)> folder As String)
        Sub GetArguments(<Out, MarshalAs(UnmanagedType.LPWStr)> arguments As StringBuilder, size As Integer)
        Sub SetArguments(<MarshalAs(UnmanagedType.LPWStr)> arguments As String)
        Sub GetHotkey(ByRef hotkey As Short)
        Sub SetHotkey(hotkey As Short)
        Sub GetShowCmd(ByRef show As Integer)
        Sub SetShowCmd(show As Integer)
        Sub GetIconLocation(<Out, MarshalAs(UnmanagedType.LPWStr)> file As StringBuilder, size As Integer, ByRef index As Integer)
        Sub SetIconLocation(<MarshalAs(UnmanagedType.LPWStr)> file As String, index As Integer)
        Sub SetRelativePath(<MarshalAs(UnmanagedType.LPWStr)> file As String, reserved As UInteger)
        Sub Resolve(window As IntPtr, flags As UInteger)
        Sub SetPath(<MarshalAs(UnmanagedType.LPWStr)> file As String)
    End Interface
End Module
