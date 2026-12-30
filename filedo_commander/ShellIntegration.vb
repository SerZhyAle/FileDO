Option Strict On
Option Explicit On
Option Infer On

Imports System.Collections.Concurrent
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Threading
Imports System.Windows.Interop

' Windows' own pieces inside the panels (FILEDO-0401): the shell icon of each row and the Explorer
' right-click menu on the selection.

Public Enum IconMode
    None = 0
    Standard = 1   ' the icon of the file's kind (by extension), never reads the file
    Own = 2        ' each item's own icon (programs, icons, shortcuts, customised folders), also on network shares
End Enum

' Shell icons, cached: small ones, and large ones for panel rows taller than a small icon (FILEDO-1887).
' Standard icons come by extension on the screen thread (no disk access); a file's own icon is read on a
' background thread of its own and the panel is drawn again when it arrives - a slow share never holds
' the list.
Public NotInheritable Class ShellIcons

    Public Property Mode As IconMode = IconMode.Own
    Public Property OwnOnNetwork As Boolean = True

    ' Raised (on the screen thread) when an own icon arrived and the panel should draw again.
    Public Event IconArrived As EventHandler

    Private ReadOnly _byKind As New Dictionary(Of String, ImageSource)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _own As New ConcurrentDictionary(Of String, ImageSource)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _queue As New BlockingCollection(Of String)()
    Private ReadOnly _queued As New ConcurrentDictionary(Of String, Byte)(StringComparer.OrdinalIgnoreCase)
    Private ReadOnly _dispatcher As Threading.Dispatcher
    Private _worker As Thread

    ' Extensions whose files carry their own icon.
    Private Shared ReadOnly OwnIconExts As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase) From {
        "exe", "ico", "lnk", "url", "cur", "ani", "scr", "msc", "appref-ms", "cpl"}

    Public Sub New()
        _dispatcher = Threading.Dispatcher.CurrentDispatcher
    End Sub

    ' The icon to draw for a row now; Nothing when icons are off.
    Public Function IconFor(folder As String, item As PanelItem, Optional large As Boolean = False) As ImageSource
        If Mode = IconMode.None OrElse item Is Nothing Then Return Nothing
        If item.IsParent Then Return KindIcon("", True, large)
        If item.IsRemoteDrive Then Return DriveIcon(item.RemoteDriveType.Value, large)
        If Mode = IconMode.Own AndAlso CarriesOwnIcon(item) AndAlso Not String.IsNullOrEmpty(folder) Then
            Dim isNetwork = folder.StartsWith("\\", StringComparison.Ordinal) OrElse
                            IsNetworkDrive(folder)
            If Not isNetwork OrElse OwnOnNetwork Then
                Dim full = Path.Combine(folder, item.Name)
                Dim own As ImageSource = Nothing
                Dim key = If(large, LargeMark & full, full)
                If _own.TryGetValue(key, own) Then
                    If own IsNot Nothing Then Return own
                Else
                    Enqueue(key)
                End If
            End If
        End If
        Return KindIcon(If(item.IsFolder, "", item.Ext), item.IsFolder, large)
    End Function

    ' Windows reads a folder's desktop.ini (its own icon) only when the folder is ReadOnly or System
    ' (FILEDO-0584); every other folder keeps the cached generic icon.
    Private Shared Function CarriesOwnIcon(item As PanelItem) As Boolean
        If item.IsFolder Then Return (item.Attributes And (FileAttributes.ReadOnly Or FileAttributes.System)) <> 0
        Return OwnIconExts.Contains(item.Ext)
    End Function

    Private Shared Function IsNetworkDrive(folder As String) As Boolean
        Try
            Dim root = Path.GetPathRoot(folder)
            If String.IsNullOrEmpty(root) OrElse root.Length < 2 Then Return False
            Return New DriveInfo(root).DriveType = DriveType.Network
        Catch
            Return False
        End Try
    End Function

    Public Function KindIcon(ext As String, isFolder As Boolean, Optional large As Boolean = False) As ImageSource
        Dim key = If(large, LargeMark, "") & If(isFolder, "<folder>", "." & ext)
        Dim icon As ImageSource = Nothing
        If _byKind.TryGetValue(key, icon) Then Return icon
        icon = Load(If(isFolder, "folder", "file." & ext), If(isFolder, FILE_ATTRIBUTE_DIRECTORY, FILE_ATTRIBUTE_NORMAL), True, large)
        _byKind(key) = icon
        Return icon
    End Function

    ' Windows stock drive icon for a remote drive type (zero disk I/O, cached beside KindIcon).
    Public Function DriveIcon(kind As DriveType, Optional large As Boolean = False) As ImageSource
        Dim key = If(large, LargeMark, "") & "<drive:" & CInt(kind).ToString(Globalization.CultureInfo.InvariantCulture) & ">"
        Dim icon As ImageSource = Nothing
        If _byKind.TryGetValue(key, icon) Then Return icon
        Dim siid As UInteger
        Select Case kind
            Case DriveType.Removable : siid = SIID_DRIVEREMOVE
            Case DriveType.Fixed : siid = SIID_DRIVEFIXED
            Case DriveType.Network : siid = SIID_DRIVENET
            Case DriveType.CDRom : siid = SIID_DRIVECD
            Case DriveType.Ram : siid = SIID_DRIVERAM
            Case Else : siid = SIID_DRIVEUNKNOWN
        End Select
        icon = LoadStockIcon(siid, large)
        If icon Is Nothing AndAlso siid = SIID_DRIVEUNKNOWN Then icon = LoadStockIcon(SIID_DRIVEFIXED, large)
        If icon Is Nothing Then icon = KindIcon("", True, large)
        _byKind(key) = icon
        Return icon
    End Function

    Private Shared Function LoadStockIcon(siid As UInteger, large As Boolean) As ImageSource
        Dim info As New SHSTOCKICONINFO()
        info.cbSize = CUInt(Marshal.SizeOf(info))
        If large Then
            If SHGetStockIconInfo(siid, SHGSI_SYSICONINDEX, info) = 0 Then
                Dim fromList = FromHandle(ExtraLargeIcon(info.iSysImageIndex))
                If fromList IsNot Nothing Then Return fromList
            End If
        End If
        Dim flags = SHGSI_ICON Or If(large, SHGSI_LARGEICON, SHGSI_SMALLICON)
        info = New SHSTOCKICONINFO()
        info.cbSize = CUInt(Marshal.SizeOf(info))
        If SHGetStockIconInfo(siid, flags, info) <> 0 Then Return Nothing
        Return FromHandle(info.hIcon)
    End Function

    ' Starts a cache key that holds a large icon; '|' cannot be part of a path or an extension.
    Private Const LargeMark As String = "|"

    Private Sub Enqueue(key As String)
        If Not _queued.TryAdd(key, 0) Then Return
        If _worker Is Nothing Then
            _worker = New Thread(AddressOf WorkLoop) With {.IsBackground = True, .Name = "Commander icons"}
            _worker.SetApartmentState(ApartmentState.STA)
            _worker.Start()
        End If
        _queue.Add(key)
    End Sub

    Private Sub WorkLoop()
        For Each key In _queue.GetConsumingEnumerable()
            Dim large = key.StartsWith(LargeMark, StringComparison.Ordinal)
            Dim icon = Load(If(large, key.Substring(LargeMark.Length), key), 0, False, large)
            If _own.Count > 4000 Then _own.Clear()
            _own(key) = icon
            _queued.TryRemove(key, Nothing)
            If icon IsNot Nothing Then _dispatcher.BeginInvoke(Sub() RaiseEvent IconArrived(Me, EventArgs.Empty))
        Next
    End Sub

    ' One icon from the shell, frozen so any thread may hand it over. A large one is the shell's 48 px
    ' picture (at 100 %), which a tall panel row draws scaled down; without it the 32 px one serves.
    Friend Shared Function Load(path As String, attributes As UInteger, byKind As Boolean,
                                Optional large As Boolean = False) As ImageSource
        Dim info As New SHFILEINFOW()
        Dim kind = If(byKind, SHGFI_USEFILEATTRIBUTES, 0UI)
        If large Then
            Dim found = SHGetFileInfoW(path, attributes, info, CUInt(Marshal.SizeOf(info)), kind Or SHGFI_SYSICONINDEX)
            If found <> IntPtr.Zero Then
                Dim fromList = FromHandle(ExtraLargeIcon(info.iIcon))
                If fromList IsNot Nothing Then Return fromList
            End If
        End If
        Dim flags = kind Or SHGFI_ICON Or If(large, SHGFI_LARGEICON, SHGFI_SMALLICON)
        Dim ok = SHGetFileInfoW(path, attributes, info, CUInt(Marshal.SizeOf(info)), flags)
        If ok = IntPtr.Zero Then Return Nothing
        Return FromHandle(info.hIcon)
    End Function

    ' The bitmap of an icon handle, which is destroyed here; Nothing for no handle.
    Private Shared Function FromHandle(handle As IntPtr) As ImageSource
        If handle = IntPtr.Zero Then Return Nothing
        Try
            Dim source = Imaging.CreateBitmapSourceFromHIcon(handle, Int32Rect.Empty, BitmapSizeOptions.FromEmptyOptions())
            source.Freeze()
            Return source
        Catch
            Return Nothing
        Finally
            DestroyIcon(handle)
        End Try
    End Function

    Private Shared Function ExtraLargeIcon(index As Integer) As IntPtr
        Dim list = IntPtr.Zero
        Dim iid = New Guid("46EB5926-582E-4017-9FDF-E8998DAA0950")   ' IImageList, usable as HIMAGELIST
        If SHGetImageList(SHIL_EXTRALARGE, iid, list) <> 0 OrElse list = IntPtr.Zero Then Return IntPtr.Zero
        Try
            Return ImageList_GetIcon(list, index, ILD_TRANSPARENT)
        Finally
            Marshal.Release(list)
        End Try
    End Function

    ' Extracts a specific icon index from an .exe, .dll, .icl or .ico file (e.g. Total Commander's
    ' wcmicons.dll,12 or shell32.dll,3), frozen so any thread may hand it over.
    Friend Shared Function LoadFromIndex(path As String, index As Integer, large As Boolean) As ImageSource
        Dim largeIcons(0) As IntPtr
        Dim smallIcons(0) As IntPtr
        Dim count = ExtractIconExW(path, index, largeIcons, smallIcons, 1UI)
        If count = 0UI Then Return Nothing
        Try
            Dim chosen = If(large,
                            If(largeIcons(0) <> IntPtr.Zero, largeIcons(0), smallIcons(0)),
                            If(smallIcons(0) <> IntPtr.Zero, smallIcons(0), largeIcons(0)))
            If chosen = IntPtr.Zero Then Return Nothing
            Dim source = Imaging.CreateBitmapSourceFromHIcon(chosen, Int32Rect.Empty, BitmapSizeOptions.FromEmptyOptions())
            source.Freeze()
            Return source
        Catch
            Return Nothing
        Finally
            If largeIcons(0) <> IntPtr.Zero Then DestroyIcon(largeIcons(0))
            If smallIcons(0) <> IntPtr.Zero Then DestroyIcon(smallIcons(0))
        End Try
    End Function

    Private Const SHGFI_ICON As UInteger = &H100UI
    Private Const SHGFI_SMALLICON As UInteger = &H1UI
    Private Const SHGFI_LARGEICON As UInteger = &H0UI
    Private Const SHGFI_SYSICONINDEX As UInteger = &H4000UI
    Private Const SHGSI_ICON As UInteger = &H100UI
    Private Const SHGSI_LARGEICON As UInteger = &H0UI
    Private Const SHGSI_SMALLICON As UInteger = &H1UI
    Private Const SHGSI_SYSICONINDEX As UInteger = &H4000UI
    Private Const SIID_DRIVEREMOVE As UInteger = 7UI
    Private Const SIID_DRIVEFIXED As UInteger = 8UI
    Private Const SIID_DRIVENET As UInteger = 9UI
    Private Const SIID_DRIVECD As UInteger = 11UI
    Private Const SIID_DRIVERAM As UInteger = 12UI
    Private Const SIID_DRIVEUNKNOWN As UInteger = 58UI
    Private Const SHIL_EXTRALARGE As Integer = 2
    Private Const ILD_TRANSPARENT As UInteger = &H1UI
    Private Const SHGFI_USEFILEATTRIBUTES As UInteger = &H10UI
    Private Const FILE_ATTRIBUTE_DIRECTORY As UInteger = &H10UI
    Private Const FILE_ATTRIBUTE_NORMAL As UInteger = &H80UI

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure SHFILEINFOW
        Public hIcon As IntPtr
        Public iIcon As Integer
        Public dwAttributes As UInteger
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=260)>
        Public szDisplayName As String
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=80)>
        Public szTypeName As String
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure SHSTOCKICONINFO
        Public cbSize As UInteger
        Public hIcon As IntPtr
        Public iSysImageIndex As Integer
        Public iIcon As Integer
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=260)>
        Public szPath As String
    End Structure

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function SHGetStockIconInfo(siid As UInteger, uFlags As UInteger, ByRef psii As SHSTOCKICONINFO) As Integer
    End Function

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function SHGetFileInfoW(pszPath As String, dwFileAttributes As UInteger, ByRef psfi As SHFILEINFOW,
                                           cbFileInfo As UInteger, uFlags As UInteger) As IntPtr
    End Function

    <DllImport("shell32.dll")>
    Private Shared Function SHGetImageList(iImageList As Integer, ByRef riid As Guid, ByRef ppv As IntPtr) As Integer
    End Function

    <DllImport("comctl32.dll")>
    Private Shared Function ImageList_GetIcon(himl As IntPtr, i As Integer, flags As UInteger) As IntPtr
    End Function

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode)>
    Private Shared Function ExtractIconExW(lpszFile As String, nIconIndex As Integer,
                                           phiconLarge As IntPtr(), phiconSmall As IntPtr(),
                                           nIcons As UInteger) As UInteger
    End Function

    <DllImport("user32.dll", SetLastError:=True)>
    Private Shared Function DestroyIcon(hIcon As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function
End Class

' One Commander entry added to the Explorer selection right-click menu (FILEDO-0420, FILEDO-0434, FILEDO-0630).
Public NotInheritable Class ShellMenuExtra
    Public Property Text As String = ""
    Public Property IconPath As String = ""
    Public Property ActionId As String = ""
    Public Property ProgramKey As String = ""
    Public Property SeparatorBefore As Boolean
    Public Property SubItems As List(Of ShellMenuExtra)
    Public Property Run As Action
    Public Property GlyphId As String = ""
    Public Property GroupName As String = ""
    Public Property SortOrder As Integer
    Public Property IsDeclared As Boolean
End Class

' The Explorer right-click menu for files and folders of one folder, shown at a screen point.
' IContextMenu from the items' parent shell folder; IContextMenu2/3 get the owner-drawn submenu
' messages ("Send to", "Open with") through a hook on the window. Everything runs on the screen
' thread, which is STA as the shell wants.
Public Module ShellMenu

    ' Builds the menu without showing it and returns how many items it has (0 = none could be made).
    ' The self-test uses it to prove the menu exists for a file and a folder.
    Public Function CountItems(folder As String, names As IList(Of String)) As Integer
        Dim count = 0
        Using menu = Build(IntPtr.Zero, folder, names, False)
            If menu IsNot Nothing Then count = GetMenuItemCount(menu.HMenu)
        End Using
        Return count
    End Function

    ' Shows the menu for the named items of a folder (or the folder itself when names is empty) and
    ' runs the chosen command. Returns False when the shell could not make a menu.
    ' extraText (FILEDO-0466): one item of Commander's own after the shell's, run by extra.
    Public Function Show(owner As Window, folder As String, names As IList(Of String), screenPoint As Point,
                         Optional extraText As String = Nothing, Optional extra As Action = Nothing) As Boolean
        Dim extras As New List(Of Tuple(Of String, Action))()
        If Not String.IsNullOrEmpty(extraText) Then extras.Add(Tuple.Create(extraText, extra))
        Return ShowWith(owner, folder, names, screenPoint, extras)
    End Function

    ' FILEDO-0420: several items of Commander's own after the shell's (FileDO's tools on the selection).
    Public Function ShowWith(owner As Window, folder As String, names As IList(Of String), screenPoint As Point,
                             extras As IList(Of Tuple(Of String, Action))) As Boolean
        Dim items As New List(Of ShellMenuExtra)()
        If extras IsNot Nothing Then
            For Each pair In extras
                items.Add(New ShellMenuExtra With {.Text = pair.Item1, .Run = pair.Item2})
            Next
        End If
        Return ShowWithItems(owner, folder, names, screenPoint, items)
    End Function

    ' rename: what "Rename" does. The shell leaves it to its own window, so without it the menu has no such entry.
    ' FILEDO-0434, FILEDO-0630: shows the Explorer menu with grouped Commander items, nested popup submenus, and per-program executable icons.
    Public Function ShowWithItems(owner As Window, folder As String, names As IList(Of String), screenPoint As Point,
                                  extras As IList(Of ShellMenuExtra), Optional rename As Action = Nothing) As Boolean
        Dim hwnd = New WindowInteropHelper(owner).Handle
        If hwnd = IntPtr.Zero Then Return False
        Dim extended = (Keyboard.Modifiers And ModifierKeys.Shift) <> 0
        Dim bitmaps As New List(Of IntPtr)()
        Dim commandActions As New List(Of Action)()
        Dim unattachedMenus As New List(Of IntPtr)()
        Using menu = Build(hwnd, folder, names, extended, rename IsNot Nothing)
            If menu Is Nothing Then Return False
            Dim source = HwndSource.FromHwnd(hwnd)
            Dim hook As HwndSourceHook =
                Function(h As IntPtr, msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
                    Return menu.Forward(msg, wParam, lParam, handled)
                End Function
            Try
                If extras IsNot Nothing AndAlso extras.Count > 0 Then
                    Dim beforeCount = GetMenuItemCount(menu.HMenu)
                    AppendExtras(menu.HMenu, extras, commandActions, bitmaps, unattachedMenus, beforeCount > 0)
                End If
                source?.AddHook(hook)
                Dim cmd = TrackPopupMenuEx(menu.HMenu, TPM_RETURNCMD Or TPM_RIGHTBUTTON,
                                           CInt(screenPoint.X), CInt(screenPoint.Y), hwnd, IntPtr.Zero)
                If cmd >= ExtraCommand AndAlso cmd < ExtraCommand + commandActions.Count Then
                    commandActions(cmd - ExtraCommand)?.Invoke()
                ElseIf cmd > 0 AndAlso rename IsNot Nothing AndAlso menu.VerbOf(cmd - FirstCommand) = "rename" Then
                    rename()
                ElseIf cmd > 0 Then
                    menu.Invoke(hwnd, cmd - FirstCommand, folder, screenPoint)
                End If
            Finally
                source?.RemoveHook(hook)
                For Each hSub In unattachedMenus
                    If hSub <> IntPtr.Zero Then DestroyMenu(hSub)
                Next
                For Each hbmp In bitmaps
                    DeleteObject(hbmp)
                Next
            End Try
        End Using
        Return True
    End Function

    ' Appends leaf items and nested MF_POPUP submenus to targetMenu. Attached submenus are owned by targetMenu
    ' and freed recursively when BuiltMenu.Dispose() calls DestroyMenu(menu.HMenu); unattachedMenus catches any
    ' submenu created before attachment fails or when it turns out empty.
    Private Sub AppendExtras(targetMenu As IntPtr, items As IList(Of ShellMenuExtra), commandActions As List(Of Action),
                             bitmaps As List(Of IntPtr), unattachedMenus As List(Of IntPtr), leadingSeparator As Boolean)
        If items Is Nothing OrElse items.Count = 0 Then Return
        Dim appendedAny = False
        Dim lastWasSeparator = Not leadingSeparator
        If leadingSeparator Then
            AppendMenuW(targetMenu, MF_SEPARATOR, IntPtr.Zero, Nothing)
            lastWasSeparator = True
        End If
        For Each item In items
            If item Is Nothing Then Continue For
            Dim hasSub = item.SubItems IsNot Nothing AndAlso item.SubItems.Count > 0
            If item.SubItems IsNot Nothing AndAlso Not hasSub Then Continue For
            Dim escaped = If(item.Text, "").Replace("&", "&&")
            If hasSub Then
                Dim subMenu = CreatePopupMenu()
                If subMenu = IntPtr.Zero Then Continue For
                unattachedMenus.Add(subMenu)
                AppendExtras(subMenu, item.SubItems, commandActions, bitmaps, unattachedMenus, False)
                If GetMenuItemCount(subMenu) <= 0 Then
                    DestroyMenu(subMenu)
                    unattachedMenus.Remove(subMenu)
                    Continue For
                End If
                If item.SeparatorBefore AndAlso Not lastWasSeparator AndAlso appendedAny Then
                    AppendMenuW(targetMenu, MF_SEPARATOR, IntPtr.Zero, Nothing)
                End If
                Dim pos = CUInt(GetMenuItemCount(targetMenu))
                If AppendMenuW(targetMenu, MF_POPUP, subMenu, escaped) Then
                    unattachedMenus.Remove(subMenu)
                    lastWasSeparator = False
                    appendedAny = True
                    ApplyMenuIcon(targetMenu, pos, True, item.IconPath, bitmaps)
                Else
                    DestroyMenu(subMenu)
                    unattachedMenus.Remove(subMenu)
                End If
            Else
                If item.SeparatorBefore AndAlso Not lastWasSeparator AndAlso appendedAny Then
                    AppendMenuW(targetMenu, MF_SEPARATOR, IntPtr.Zero, Nothing)
                End If
                Dim cmdId = ExtraCommand + commandActions.Count
                commandActions.Add(item.Run)
                AppendMenuW(targetMenu, MF_STRING, New IntPtr(cmdId), escaped)
                lastWasSeparator = False
                appendedAny = True
                ApplyMenuIcon(targetMenu, CUInt(cmdId), False, item.IconPath, bitmaps)
            End If
        Next
    End Sub

    Private Sub ApplyMenuIcon(targetMenu As IntPtr, itemOrPos As UInteger, byPos As Boolean, iconPath As String, bitmaps As List(Of IntPtr))
        If String.IsNullOrEmpty(iconPath) Then Return
        Dim hbmp = MenuBitmapFromFile(iconPath)
        If hbmp = IntPtr.Zero Then Return
        bitmaps.Add(hbmp)
        Dim mii As New MENUITEMINFOW()
        mii.cbSize = CUInt(Marshal.SizeOf(mii))
        mii.fMask = MIIM_BITMAP
        mii.hbmpItem = hbmp
        SetMenuItemInfoW(targetMenu, itemOrPos, byPos, mii)
    End Sub

    ' Runs one shell verb ("properties") on the named items together, as Explorer's menu would (FILEDO-0404).
    Public Function InvokeVerb(owner As Window, folder As String, names As IList(Of String), verb As String) As Boolean
        Dim hwnd = New WindowInteropHelper(owner).Handle
        Using menu = Build(hwnd, folder, names, False)
            If menu Is Nothing Then Return False
            Return menu.InvokeVerb(hwnd, verb, folder)
        End Using
    End Function

    Private Const FirstCommand As Integer = 1
    Private Const LastCommand As Integer = &H7FFF
    Private Const ExtraCommand As Integer = LastCommand + 1
    Private Const MF_STRING As UInteger = 0
    Private Const MF_POPUP As UInteger = &H10UI
    Private Const MF_SEPARATOR As UInteger = &H800

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function AppendMenuW(menu As IntPtr, flags As UInteger, id As IntPtr, text As String) As Boolean
    End Function

    Private Function Build(hwnd As IntPtr, folder As String, names As IList(Of String), extended As Boolean,
                           Optional canRename As Boolean = False) As BuiltMenu
        Dim paths As New List(Of String)()
        If names Is Nothing OrElse names.Count = 0 Then
            paths.Add(folder)
        Else
            For Each n In names
                paths.Add(Path.Combine(folder, n))
            Next
        End If
        Dim pidls As New List(Of IntPtr)()
        Dim parentObj As Object = Nothing
        Dim menuObj As Object = Nothing
        Try
            For Each p In paths
                Dim pidl As IntPtr = IntPtr.Zero
                Dim sfgao As UInteger
                If SHParseDisplayName(p, IntPtr.Zero, pidl, 0, sfgao) <> 0 OrElse pidl = IntPtr.Zero Then Return Nothing
                pidls.Add(pidl)
            Next
            Dim iidFolder = GetType(IShellFolder).GUID
            Dim parentPtr As IntPtr = IntPtr.Zero
            Dim lastId As IntPtr = IntPtr.Zero
            If SHBindToParent(pidls(0), iidFolder, parentPtr, lastId) <> 0 OrElse parentPtr = IntPtr.Zero Then Return Nothing
            parentObj = Marshal.GetObjectForIUnknown(parentPtr)
            Marshal.Release(parentPtr)
            Dim parent = DirectCast(parentObj, IShellFolder)
            Dim children(pidls.Count - 1) As IntPtr
            For i = 0 To pidls.Count - 1
                children(i) = ILFindLastID(pidls(i))
            Next
            Dim iidMenu = GetType(IContextMenu).GUID
            Dim menuPtr As IntPtr = IntPtr.Zero
            If parent.GetUIObjectOf(hwnd, CUInt(children.Length), children, iidMenu, IntPtr.Zero, menuPtr) <> 0 OrElse menuPtr = IntPtr.Zero Then Return Nothing
            menuObj = Marshal.GetObjectForIUnknown(menuPtr)
            Marshal.Release(menuPtr)
            Dim hmenu = CreatePopupMenu()
            Dim flags = CMF_NORMAL Or CMF_EXPLORE
            If canRename Then flags = flags Or CMF_CANRENAME
            If extended Then flags = flags Or CMF_EXTENDEDVERBS
            Dim hr = DirectCast(menuObj, IContextMenu).QueryContextMenu(hmenu, 0, FirstCommand, LastCommand, flags)
            If hr < 0 Then
                DestroyMenu(hmenu)
                Return Nothing
            End If
            Dim built As New BuiltMenu(hmenu, menuObj, parentObj)
            menuObj = Nothing
            parentObj = Nothing
            Return built
        Catch
            Return Nothing
        Finally
            For Each p In pidls
                CoTaskMemFree(p)
            Next
            If menuObj IsNot Nothing Then Marshal.ReleaseComObject(menuObj)
            If parentObj IsNot Nothing Then Marshal.ReleaseComObject(parentObj)
        End Try
    End Function

    Private NotInheritable Class BuiltMenu
        Implements IDisposable

        Public ReadOnly HMenu As IntPtr
        Private _menu As Object
        Private _parent As Object

        Public Sub New(hmenu As IntPtr, menu As Object, parent As Object)
            Me.HMenu = hmenu
            _menu = menu
            _parent = parent
        End Sub

        ' Owner-drawn submenus ("Send to", "Open with") need these messages.
        Public Function Forward(msg As Integer, wParam As IntPtr, lParam As IntPtr, ByRef handled As Boolean) As IntPtr
            If msg <> WM_INITMENUPOPUP AndAlso msg <> WM_DRAWITEM AndAlso msg <> WM_MEASUREITEM AndAlso msg <> WM_MENUCHAR Then Return IntPtr.Zero
            Try
                Dim m3 = TryCast(_menu, IContextMenu3)
                If m3 IsNot Nothing Then
                    Dim result As IntPtr = IntPtr.Zero
                    If m3.HandleMenuMsg2(CUInt(msg), wParam, lParam, result) = 0 Then
                        handled = True
                        Return result
                    End If
                    Return IntPtr.Zero
                End If
                Dim m2 = TryCast(_menu, IContextMenu2)
                If m2 IsNot Nothing AndAlso m2.HandleMenuMsg(CUInt(msg), wParam, lParam) = 0 Then
                    handled = True
                    Return If(msg = WM_INITMENUPOPUP, IntPtr.Zero, New IntPtr(1))
                End If
            Catch
            End Try
            Return IntPtr.Zero
        End Function

        ' The language-independent name of a command ("rename"); "" when it has none.
        Public Function VerbOf(offset As Integer) As String
            Dim text = Marshal.AllocHGlobal(512)
            Try
                Marshal.WriteInt16(text, 0)
                If DirectCast(_menu, IContextMenu).GetCommandString(New UIntPtr(CUInt(offset)), GCS_VERBW, IntPtr.Zero, text, 256UI) <> 0 Then Return ""
                Return If(Marshal.PtrToStringUni(text), "").ToLowerInvariant()
            Catch
                Return ""
            Finally
                Marshal.FreeHGlobal(text)
            End Try
        End Function

        Public Function InvokeVerb(hwnd As IntPtr, verb As String, folder As String) As Boolean
            Dim verbA = Marshal.StringToHGlobalAnsi(verb)
            Dim verbW = Marshal.StringToHGlobalUni(verb)
            Dim dirA = Marshal.StringToHGlobalAnsi(folder)
            Dim dirW = Marshal.StringToHGlobalUni(folder)
            Try
                Dim info As New CMINVOKECOMMANDINFOEX()
                info.cbSize = Marshal.SizeOf(info)
                info.fMask = CMIC_MASK_UNICODE
                info.hwnd = hwnd
                info.lpVerb = verbA
                info.lpVerbW = verbW
                info.lpDirectory = dirA
                info.lpDirectoryW = dirW
                info.nShow = SW_SHOWNORMAL
                Return DirectCast(_menu, IContextMenu).InvokeCommand(info) >= 0
            Catch
                Return False
            Finally
                Marshal.FreeHGlobal(verbA)
                Marshal.FreeHGlobal(verbW)
                Marshal.FreeHGlobal(dirA)
                Marshal.FreeHGlobal(dirW)
            End Try
        End Function

        Public Sub Invoke(hwnd As IntPtr, offset As Integer, folder As String, at As Point)
            Dim dirA = Marshal.StringToHGlobalAnsi(folder)
            Dim dirW = Marshal.StringToHGlobalUni(folder)
            Try
                Dim info As New CMINVOKECOMMANDINFOEX()
                info.cbSize = Marshal.SizeOf(info)
                info.fMask = CMIC_MASK_UNICODE Or CMIC_MASK_PTINVOKE
                If (Keyboard.Modifiers And ModifierKeys.Control) <> 0 Then info.fMask = info.fMask Or CMIC_MASK_CONTROL_DOWN
                If (Keyboard.Modifiers And ModifierKeys.Shift) <> 0 Then info.fMask = info.fMask Or CMIC_MASK_SHIFT_DOWN
                info.hwnd = hwnd
                info.lpVerb = New IntPtr(offset)
                info.lpVerbW = New IntPtr(offset)
                info.lpDirectory = dirA
                info.lpDirectoryW = dirW
                info.nShow = SW_SHOWNORMAL
                info.ptInvoke = New NATIVEPOINT With {.x = CInt(at.X), .y = CInt(at.Y)}
                DirectCast(_menu, IContextMenu).InvokeCommand(info)
            Catch
                ' A shell extension that fails its own command leaves Commander as it was.
            Finally
                Marshal.FreeHGlobal(dirA)
                Marshal.FreeHGlobal(dirW)
            End Try
        End Sub

        Public Sub Dispose() Implements IDisposable.Dispose
            If HMenu <> IntPtr.Zero Then DestroyMenu(HMenu)
            If _menu IsNot Nothing Then Marshal.ReleaseComObject(_menu)
            If _parent IsNot Nothing Then Marshal.ReleaseComObject(_parent)
            _menu = Nothing
            _parent = Nothing
        End Sub
    End Class

    Private Const GCS_VERBW As UInteger = 4
    Private Const CMF_NORMAL As UInteger = 0
    Private Const CMF_EXPLORE As UInteger = 4
    Private Const CMF_CANRENAME As UInteger = &H10UI
    Private Const CMF_EXTENDEDVERBS As UInteger = &H100UI
    Private Const TPM_RETURNCMD As UInteger = &H100UI
    Private Const TPM_RIGHTBUTTON As UInteger = 2
    Private Const CMIC_MASK_UNICODE As Integer = &H4000
    Private Const CMIC_MASK_PTINVOKE As Integer = &H20000000
    Private Const CMIC_MASK_SHIFT_DOWN As Integer = &H10000000
    Private Const CMIC_MASK_CONTROL_DOWN As Integer = &H40000000
    Private Const SW_SHOWNORMAL As Integer = 1
    Private Const WM_INITMENUPOPUP As Integer = &H117
    Private Const WM_DRAWITEM As Integer = &H2B
    Private Const WM_MEASUREITEM As Integer = &H2C
    Private Const WM_MENUCHAR As Integer = &H120

    <StructLayout(LayoutKind.Sequential)>
    Private Structure NATIVEPOINT
        Public x As Integer
        Public y As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure CMINVOKECOMMANDINFOEX
        Public cbSize As Integer
        Public fMask As Integer
        Public hwnd As IntPtr
        Public lpVerb As IntPtr
        Public lpParameters As IntPtr
        Public lpDirectory As IntPtr
        Public nShow As Integer
        Public dwHotKey As Integer
        Public hIcon As IntPtr
        Public lpTitle As IntPtr
        Public lpVerbW As IntPtr
        Public lpParametersW As IntPtr
        Public lpDirectoryW As IntPtr
        Public lpTitleW As IntPtr
        Public ptInvoke As NATIVEPOINT
    End Structure

    <ComImport, Guid("000214E6-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IShellFolder
        <PreserveSig> Function ParseDisplayName(hwnd As IntPtr, pbc As IntPtr, <MarshalAs(UnmanagedType.LPWStr)> pszDisplayName As String,
                                                ByRef pchEaten As UInteger, ByRef ppidl As IntPtr, ByRef pdwAttributes As UInteger) As Integer
        <PreserveSig> Function EnumObjects(hwnd As IntPtr, grfFlags As Integer, ByRef ppenumIDList As IntPtr) As Integer
        <PreserveSig> Function BindToObject(pidl As IntPtr, pbc As IntPtr, ByRef riid As Guid, ByRef ppv As IntPtr) As Integer
        <PreserveSig> Function BindToStorage(pidl As IntPtr, pbc As IntPtr, ByRef riid As Guid, ByRef ppv As IntPtr) As Integer
        <PreserveSig> Function CompareIDs(lParam As IntPtr, pidl1 As IntPtr, pidl2 As IntPtr) As Integer
        <PreserveSig> Function CreateViewObject(hwndOwner As IntPtr, ByRef riid As Guid, ByRef ppv As IntPtr) As Integer
        <PreserveSig> Function GetAttributesOf(cidl As UInteger, <MarshalAs(UnmanagedType.LPArray)> apidl As IntPtr(), ByRef rgfInOut As UInteger) As Integer
        <PreserveSig> Function GetUIObjectOf(hwndOwner As IntPtr, cidl As UInteger, <MarshalAs(UnmanagedType.LPArray)> apidl As IntPtr(),
                                             ByRef riid As Guid, rgfReserved As IntPtr, ByRef ppv As IntPtr) As Integer
        <PreserveSig> Function GetDisplayNameOf(pidl As IntPtr, uFlags As UInteger, pName As IntPtr) As Integer
        <PreserveSig> Function SetNameOf(hwnd As IntPtr, pidl As IntPtr, <MarshalAs(UnmanagedType.LPWStr)> pszName As String,
                                         uFlags As UInteger, ByRef ppidlOut As IntPtr) As Integer
    End Interface

    <ComImport, Guid("000214E4-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IContextMenu
        <PreserveSig> Function QueryContextMenu(hmenu As IntPtr, indexMenu As UInteger, idCmdFirst As Integer, idCmdLast As Integer, uFlags As UInteger) As Integer
        <PreserveSig> Function InvokeCommand(ByRef pici As CMINVOKECOMMANDINFOEX) As Integer
        <PreserveSig> Function GetCommandString(idcmd As UIntPtr, uflags As UInteger, reserved As IntPtr, pszName As IntPtr, cchMax As UInteger) As Integer
    End Interface

    <ComImport, Guid("000214F4-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IContextMenu2
        <PreserveSig> Function QueryContextMenu(hmenu As IntPtr, indexMenu As UInteger, idCmdFirst As Integer, idCmdLast As Integer, uFlags As UInteger) As Integer
        <PreserveSig> Function InvokeCommand(ByRef pici As CMINVOKECOMMANDINFOEX) As Integer
        <PreserveSig> Function GetCommandString(idcmd As UIntPtr, uflags As UInteger, reserved As IntPtr, pszName As IntPtr, cchMax As UInteger) As Integer
        <PreserveSig> Function HandleMenuMsg(uMsg As UInteger, wParam As IntPtr, lParam As IntPtr) As Integer
    End Interface

    <ComImport, Guid("BCFCE0A0-EC17-11D0-8D10-00A0C90F2719"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)>
    Private Interface IContextMenu3
        <PreserveSig> Function QueryContextMenu(hmenu As IntPtr, indexMenu As UInteger, idCmdFirst As Integer, idCmdLast As Integer, uFlags As UInteger) As Integer
        <PreserveSig> Function InvokeCommand(ByRef pici As CMINVOKECOMMANDINFOEX) As Integer
        <PreserveSig> Function GetCommandString(idcmd As UIntPtr, uflags As UInteger, reserved As IntPtr, pszName As IntPtr, cchMax As UInteger) As Integer
        <PreserveSig> Function HandleMenuMsg(uMsg As UInteger, wParam As IntPtr, lParam As IntPtr) As Integer
        <PreserveSig> Function HandleMenuMsg2(uMsg As UInteger, wParam As IntPtr, lParam As IntPtr, ByRef plResult As IntPtr) As Integer
    End Interface

    <DllImport("shell32.dll", CharSet:=CharSet.Unicode)>
    Private Function SHParseDisplayName(pszName As String, pbc As IntPtr, ByRef ppidl As IntPtr, sfgaoIn As UInteger, ByRef psfgaoOut As UInteger) As Integer
    End Function

    <DllImport("shell32.dll")>
    Private Function SHBindToParent(pidl As IntPtr, ByRef riid As Guid, ByRef ppv As IntPtr, ByRef ppidlLast As IntPtr) As Integer
    End Function

    <DllImport("shell32.dll")>
    Private Function ILFindLastID(pidl As IntPtr) As IntPtr
    End Function

    <DllImport("ole32.dll")>
    Private Sub CoTaskMemFree(pv As IntPtr)
    End Sub

    <DllImport("user32.dll")>
    Private Function CreatePopupMenu() As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Function DestroyMenu(hMenu As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetMenuItemCount(hMenu As IntPtr) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Function TrackPopupMenuEx(hmenu As IntPtr, fuFlags As UInteger, x As Integer, y As Integer, hwnd As IntPtr, lptpm As IntPtr) As Integer
    End Function

    ' Converts a file's small shell icon into a 32-bit ARGB HBITMAP for Win32 HMENU items; caller frees via DeleteObject.
    Friend Function MenuBitmapFromFile(iconPath As String) As IntPtr
        If String.IsNullOrWhiteSpace(iconPath) Then Return IntPtr.Zero
        Dim info As New MENU_SHFILEINFOW()
        Dim flags = &H101UI ' SHGFI_ICON Or SHGFI_SMALLICON
        Dim ok = MenuSHGetFileInfoW(iconPath, 0UI, info, CUInt(Marshal.SizeOf(info)), flags)
        If ok = IntPtr.Zero OrElse info.hIcon = IntPtr.Zero Then
            ok = MenuSHGetFileInfoW("program.exe", &H80UI, info, CUInt(Marshal.SizeOf(info)), flags Or &H10UI)
        End If
        If ok = IntPtr.Zero OrElse info.hIcon = IntPtr.Zero Then Return IntPtr.Zero
        Dim cx = Math.Max(16, GetSystemMetrics(49)) ' SM_CXSMICON
        Dim cy = Math.Max(16, GetSystemMetrics(50)) ' SM_CYSMICON
        Dim screenDc = GetDC(IntPtr.Zero)
        Dim memDc = CreateCompatibleDC(screenDc)
        Dim hbmp = IntPtr.Zero
        Try
            Dim bmi As New BITMAPINFO()
            bmi.bmiHeader.biSize = Marshal.SizeOf(bmi.bmiHeader)
            bmi.bmiHeader.biWidth = cx
            bmi.bmiHeader.biHeight = cy
            bmi.bmiHeader.biPlanes = 1
            bmi.bmiHeader.biBitCount = 32
            Dim bits As IntPtr = IntPtr.Zero
            hbmp = CreateDIBSection(memDc, bmi, 0UI, bits, IntPtr.Zero, 0UI)
            If hbmp <> IntPtr.Zero Then
                Dim old = SelectObject(memDc, hbmp)
                Try
                    DrawIconEx(memDc, 0, 0, info.hIcon, cx, cy, 0UI, IntPtr.Zero, 3UI)
                Finally
                    SelectObject(memDc, old)
                End Try
            End If
        Catch
            If hbmp <> IntPtr.Zero Then
                DeleteObject(hbmp)
                hbmp = IntPtr.Zero
            End If
        Finally
            If memDc <> IntPtr.Zero Then DeleteDC(memDc)
            If screenDc <> IntPtr.Zero Then ReleaseDC(IntPtr.Zero, screenDc)
            MenuDestroyIcon(info.hIcon)
        End Try
        Return hbmp
    End Function

    Private Const MIIM_BITMAP As UInteger = &H80UI

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure MENUITEMINFOW
        Public cbSize As UInteger
        Public fMask As UInteger
        Public fType As UInteger
        Public fState As UInteger
        Public wID As UInteger
        Public hSubMenu As IntPtr
        Public hbmpChecked As IntPtr
        Public hbmpUnchecked As IntPtr
        Public dwItemData As IntPtr
        Public dwTypeData As IntPtr
        Public cch As UInteger
        Public hbmpItem As IntPtr
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure BITMAPINFOHEADER
        Public biSize As Integer
        Public biWidth As Integer
        Public biHeight As Integer
        Public biPlanes As Short
        Public biBitCount As Short
        Public biCompression As Integer
        Public biSizeImage As Integer
        Public biXPelsPerMeter As Integer
        Public biYPelsPerMeter As Integer
        Public biClrUsed As Integer
        Public biClrImportant As Integer
    End Structure

    <StructLayout(LayoutKind.Sequential)>
    Private Structure BITMAPINFO
        Public bmiHeader As BITMAPINFOHEADER
        Public bmiColors As UInteger
    End Structure

    <StructLayout(LayoutKind.Sequential, CharSet:=CharSet.Unicode)>
    Private Structure MENU_SHFILEINFOW
        Public hIcon As IntPtr
        Public iIcon As Integer
        Public dwAttributes As UInteger
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=260)>
        Public szDisplayName As String
        <MarshalAs(UnmanagedType.ByValTStr, SizeConst:=80)>
        Public szTypeName As String
    End Structure

    <DllImport("shell32.dll", EntryPoint:="SHGetFileInfoW", CharSet:=CharSet.Unicode)>
    Private Function MenuSHGetFileInfoW(pszPath As String, dwFileAttributes As UInteger, ByRef psfi As MENU_SHFILEINFOW,
                                        cbFileInfo As UInteger, uFlags As UInteger) As IntPtr
    End Function

    <DllImport("user32.dll", EntryPoint:="DestroyIcon", SetLastError:=True)>
    Private Function MenuDestroyIcon(hIcon As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll", CharSet:=CharSet.Unicode)>
    Private Function SetMenuItemInfoW(hMenu As IntPtr, item As UInteger, <MarshalAs(UnmanagedType.Bool)> fByPos As Boolean,
                                      ByRef lpmii As MENUITEMINFOW) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("user32.dll")>
    Private Function GetSystemMetrics(nIndex As Integer) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Function GetDC(hWnd As IntPtr) As IntPtr
    End Function

    <DllImport("user32.dll")>
    Private Function ReleaseDC(hWnd As IntPtr, hDC As IntPtr) As Integer
    End Function

    <DllImport("user32.dll")>
    Private Function DrawIconEx(hdc As IntPtr, xLeft As Integer, yTop As Integer, hIcon As IntPtr,
                                cxWidth As Integer, cyWidth As Integer, istepIfAniCur As UInteger,
                                hbrFlickerFreeDraw As IntPtr, diFlags As UInteger) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("gdi32.dll")>
    Private Function CreateCompatibleDC(hdc As IntPtr) As IntPtr
    End Function

    <DllImport("gdi32.dll")>
    Private Function DeleteDC(hdc As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function

    <DllImport("gdi32.dll")>
    Private Function CreateDIBSection(hdc As IntPtr, ByRef pbmi As BITMAPINFO, usage As UInteger,
                                      ByRef ppvBits As IntPtr, hSection As IntPtr, offset As UInteger) As IntPtr
    End Function

    <DllImport("gdi32.dll")>
    Private Function SelectObject(hdc As IntPtr, hgdiobj As IntPtr) As IntPtr
    End Function

    <DllImport("gdi32.dll")>
    Private Function DeleteObject(hObject As IntPtr) As <MarshalAs(UnmanagedType.Bool)> Boolean
    End Function
End Module
