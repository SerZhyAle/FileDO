Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' The two key schemes (FILEDO-0402, research 07-key-map sections 3-6): Total Commander (the default
' for a new user) and Norton Commander / DOS Navigator (Norton's key where it has one, DOS Navigator's
' otherwise). The keys all three agree on, and every alias that clashes with nothing, are shared; the
' scheme decides the keys they disagree on. Alt+letter keys of the Norton scheme are its own: in the
' Total Commander scheme Alt+letter opens the menus. Windows keys always win (ChordRules.FixedChords).
Public Enum KeyScheme
    TotalCommander
    NortonDos
End Enum

' Where typed letters go in a panel.
Public Enum TypingMode
    FollowScheme   ' Total Commander: filter; Norton Commander / DOS Navigator: command line
    Filter         ' typing filters the list by the start of the name; the list keeps the focus
    Jump           ' typing moves the cursor to the first name that starts so
    CommandLine    ' letters go to the command line until Esc or Enter
End Enum

Public Module KeyTables

    ' Same in every scheme; never assignable.
    Friend ReadOnly Fixed As String() = {"F1=app.help", "F10=app.menu", "Shift+F10=panel.selectionMenu", "Alt+F4=app.quit"}

    Friend ReadOnly SharedKeys As String() = {
        "Tab=panel.other", "Ctrl+J=jobs.focus", "Ctrl+U=panel.swap","Ctrl+Shift+U=panel.swapTabs",
        "Backspace=nav.parent", "Ctrl+PageUp=nav.parent", "Ctrl+Backslash=nav.root", "Ctrl+PageDown=nav.into",
        "Alt+Left=nav.back", "Alt+Right=nav.forward", "Alt+Down=nav.history", "Alt+Backspace=nav.history",
        "Ctrl+D=nav.hotlist", "Alt+F1=nav.driveLeft", "Alt+F2=nav.driveRight",
        "Ctrl+Left=nav.leftToCursor", "Ctrl+Right=nav.rightToCursor",
        "Ctrl+T=tab.new", "Ctrl+Shift+T=tab.newBackground", "Ctrl+W=tab.close", "Ctrl+Shift+W=tab.closeOthers", "Ctrl+Shift+E=workspace.switch",
        "Ctrl+Tab=tab.next", "Ctrl+Shift+Tab=tab.prev", "Ctrl+Up=tab.cursorFolder", "Ctrl+Shift+Up=tab.cursorFolderOther",
        "Ctrl+Shift+A=view.selectedOnly", "Ctrl+R=panel.reread", "Alt+Up=path.edit", "Alt+D=path.edit", "Ctrl+L=panel.size", "Ctrl+Y=view.toggle",
        "Insert=mark.insert", "Space=mark.space", "Shift+Space=mark.toCursor",
        "NumpadAdd=mark.mask", "NumpadSubtract=mark.unmask", "NumpadMultiply=mark.invert", "NumpadDivide=mark.restore",
        "Ctrl+A=mark.all", "Alt+NumpadAdd=mark.sameExt", "Alt+NumpadSubtract=mark.sameExtOff",
        "Ctrl+Shift+NumpadAdd=mark.sameExt", "Ctrl+Shift+NumpadSubtract=mark.sameExtOff",
        "Ctrl+Alt+NumpadAdd=mark.sameColour", "Ctrl+Alt+NumpadSubtract=mark.sameColourOff",
        "Ctrl+Enter=cmdline.name", "Ctrl+Shift+Enter=cmdline.path", "Ctrl+BracketLeft=cmdline.leftPath",
        "Ctrl+BracketRight=cmdline.rightPath", "Ctrl+E=cmdline.prev", "Alt+F8=cmdline.history", "Ctrl+Down=cmdline.history", "Ctrl+Shift+H=cmdline.launches",
        "Ctrl+Shift+P=app.commandList", "F9=app.menu", "F11=app.fullScreen", "Shift+Esc=app.minimize",
        "Shift+Enter=app.openExplorer", "Ctrl+F=filter.quick", "Ctrl+S=filter.quick", "Ctrl+Shift+S=filter.last",
        "Ctrl+F3=sort.name", "Ctrl+F4=sort.ext", "Ctrl+F5=sort.date", "Ctrl+F6=sort.size", "Ctrl+F9=file.print",
        "Ctrl+F10=show.all", "Ctrl+F11=show.programs", "Ctrl+F12=show.mask",
        "F3=file.view", "F4=file.edit", "F5=files.copy", "F6=files.move", "F7=folder.new", "Shift+F7=folder.newInTarget",
        "F8=files.delete", "Delete=files.delete", "Shift+Delete=files.deleteNow", "Shift+F5=files.copyHere",
        "Shift+F6=file.rename", "F12=files.copyNames", "Shift+F12=files.copyNamesOnly", "Ctrl+Insert=files.copyNamesOnly",
        "Ctrl+Alt+T=app.console", "Ctrl+Alt+P=app.powershell", "Alt+Enter=file.properties",
        "Ctrl+C=clip.copy", "Ctrl+X=clip.cut", "Ctrl+V=clip.paste", "Ctrl+Z=run.undo",
        "Shift+F3=file.viewByName", "Shift+F4=file.newText", "Alt+F3=file.viewAlt", "Shift+Alt+F4=file.editAlt",
        "Ctrl+Q=view.quick", "Ctrl+Shift+Q=view.quickWindow", "Alt+F7=find.files", "Shift+Alt+F7=find.filesApart",
        "Ctrl+B=view.branch", "Ctrl+Shift+B=view.branchSelected", "Ctrl+Shift+F1=view.thumbnails",
        "Ctrl+Shift+F5=file.shortcut", "Shift+Alt+F11=bar.focusTop", "Shift+Alt+F12=bar.focusSide",
        "Ctrl+Alt+F1=bar.pinned.1", "Ctrl+Alt+F2=bar.pinned.2", "Ctrl+Alt+F3=bar.pinned.3", "Ctrl+Alt+F4=bar.pinned.4", "Ctrl+Alt+F5=arc.pack", "Ctrl+Shift+Alt+F5=bar.pinned.5",
        "Ctrl+Alt+F6=bar.pinned.6", "Ctrl+Alt+F7=bar.pinned.7", "Ctrl+Alt+F8=bar.pinned.8", "Ctrl+Alt+F9=bar.pinned.9",
        "Ctrl+Alt+F10=bar.pinned.10", "Ctrl+Alt+F11=bar.pinned.11", "Ctrl+Alt+F12=bar.pinned.12",
        "Alt+F5=arc.pack", "Shift+Alt+F5=arc.packMove", "Alt+F9=arc.unpack",
        "Shift+Alt+F9=arc.test", "Alt+P=arc.pack", "Alt+U=arc.unpackHere",
        "Shift+Alt+Enter=tool.sizes", "Shift+Alt+F6=files.offload",
        "Ctrl+M=files.multiRename", "Alt+F10=view.tree", "Ctrl+Shift+D=sort.mode",
        "Ctrl+1=view.columns", "Ctrl+2=view.columns", "Ctrl+3=view.columns", "Ctrl+4=view.columns", "Ctrl+5=view.columns",
        "Ctrl+6=view.columns", "Ctrl+7=view.columns", "Ctrl+8=view.columns", "Ctrl+9=view.columns", "Ctrl+0=view.columns",
        "Ctrl+Shift+1=view.columns", "Ctrl+Shift+2=view.columns", "Ctrl+Shift+3=view.columns", "Ctrl+Shift+4=view.columns",
        "Ctrl+Shift+F2=view.comments", "Ctrl+Shift+F6=window.partNext", "Ctrl+Shift+F7=window.partPrev"
    }

    Friend ReadOnly TotalCommanderKeys As String() = {
        "F2=panel.reread", "Ctrl+F1=view.brief", "Ctrl+F2=view.full", "Ctrl+P=cmdline.curPath", "Ctrl+H=view.hidden",
        "Ctrl+NumpadAdd=mark.all", "Ctrl+NumpadSubtract=mark.none", "Shift+F8=files.deleteNow",
        "Alt+F6=arc.unpack", "Shift+F1=view.columnMenu", "Shift+F2=compare.lists", "Ctrl+F8=view.tree",
        "Ctrl+Shift+F8=view.tree", "Alt+A=files.attributes", "Alt+Q=files.attributes",
        "Alt+1=bar.category.1", "Alt+2=bar.category.2", "Alt+3=bar.category.3", "Alt+4=bar.category.4", "Alt+5=bar.category.5",
        "Alt+6=bar.menu"
    }

    Friend ReadOnly NortonDosKeys As String() = {
        "F2=menu.user", "Ctrl+F1=panel.leftOnOff", "Ctrl+F2=panel.rightOnOff", "Ctrl+P=panel.inactiveOnOff",
        "Ctrl+H=view.branch", "Ctrl+NumpadAdd=mark.sameColour", "Ctrl+NumpadSubtract=mark.sameColourOff",
        "Shift+F8=files.deleteCursor", "Alt+F6=file.rename", "Shift+F1=arc.pack", "Shift+F2=arc.unpack",
        "Ctrl+F8=sync.folders", "Alt+T=view.tree", "Alt+R=panel.reread", "Alt+X=app.quit", "Alt+E=files.attributes",
        "Alt+B=sort.menu", "Alt+I=panel.size", "Alt+G=panel.size", "Alt+K=view.columnMenu",
        "Alt+1=nav.hotlist.1", "Alt+2=nav.hotlist.2", "Alt+3=nav.hotlist.3", "Alt+4=nav.hotlist.4", "Alt+5=nav.hotlist.5",
        "Alt+6=nav.hotlist.6", "Alt+7=nav.hotlist.7", "Alt+8=nav.hotlist.8", "Alt+9=nav.hotlist.9"
    }

    ' The F-keys the bar shows (plain F1 Help is omitted when no modifier is held):
    ' Total Commander's F2-F8 and Alt+F4, Norton's F2-F10.
    Friend ReadOnly TotalCommanderBar As String() = {"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8"}
    Friend ReadOnly NortonDosBar As String() = {"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10"}

    Friend Function Pairs(lines As String()) As IEnumerable(Of KeyValuePair(Of String, String))
        Return lines.Select(Function(l)
                                Dim i = l.LastIndexOf("="c)
                                Return New KeyValuePair(Of String, String)(l.Substring(0, i), l.Substring(i + 1))
                            End Function)
    End Function
End Module

' How a call to KeyMap.Assign ended.
Public Enum AssignOutcome
    Done
    Refused   ' Reason holds the text key of the sentence that says why
    Taken     ' another action owns the key; call again with replace:=True
    Held      ' the key waits for a function of a later milestone and is never given to anything else
End Enum

Public NotInheritable Class AssignResult
    Public Property Outcome As AssignOutcome
    Public Property Reason As String
    Public Property Owner As String
End Class

' One cell of the F-key bar.
Public NotInheritable Class BarCell
    Public Property Chord As KeyChord
    ' Nothing for a key with no action or a held one: the cell shows no label.
    Public Property Action As CommanderAction
End Class

' The resolved key map of one window: Windows keys, held keys, the user's own keys, the keys of bar
' buttons (FILEDO-0437), the owner's keys read from Total Commander ("mine", filled by FILEDO-0406),
' the scheme's keys and the shared keys, in that order. Stored chords use the shared chord notation (INPUT-CHORD rule 1).
Public NotInheritable Class KeyMap
    Public Const SchemeSetting As String = "keys.scheme"
    Public Const TypingSetting As String = "keys.typing"
    Public Const F10QuitsSetting As String = "keys.f10quits"
    Public Const UserSetting As String = "keys.user"
    Public Const MineSetting As String = "keys.mine"
    ' The Windows-key chords a take-over offered, and the switch that turns them on.
    Public Const OfferedSetting As String = "keys.mineOffered"
    Public Const OfferedOnSetting As String = "keys.mineOfferedOn"

    Private ReadOnly _registry As ActionRegistry
    Private _scheme As KeyScheme
    Private ReadOnly _base As New Dictionary(Of String, String)(StringComparer.Ordinal)
    ' Chord -> action id. An empty id in User unbinds the key.
    Public ReadOnly Property User As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Public ReadOnly Property Mine As New Dictionary(Of String, String)(StringComparer.Ordinal)
    ' Chord -> action id of the keys the bars' buttons carry; filled by the window, never stored here.
    Public ReadOnly Property Buttons As New Dictionary(Of String, String)(StringComparer.Ordinal)
    Public Property F10Quits As Boolean
    Public Property Typing As TypingMode = TypingMode.FollowScheme

    Public Sub New(registry As ActionRegistry, Optional scheme As KeyScheme = KeyScheme.TotalCommander)
        _registry = registry
        Me.Scheme = scheme
    End Sub

    Public Property Scheme As KeyScheme
        Get
            Return _scheme
        End Get
        Set(value As KeyScheme)
            _scheme = value
            _base.Clear()
            For Each p In Pairs(SharedKeys).Concat(Pairs(If(value = KeyScheme.TotalCommander, TotalCommanderKeys, NortonDosKeys)))
                _base(p.Key) = p.Value
            Next
        End Set
    End Property

    ' Where typed letters go now.
    Public ReadOnly Property EffectiveTyping As TypingMode
        Get
            If Typing <> TypingMode.FollowScheme Then Return Typing
            Return If(_scheme = KeyScheme.TotalCommander, TypingMode.Filter, TypingMode.CommandLine)
        End Get
    End Property

    Private Shared Function FixedAction(text As String) As String
        For Each p In Pairs(Fixed)
            If p.Key = text Then Return p.Value
        Next
        Return Nothing
    End Function

    ' The layer a chord comes from: "windows", "held", "user", "button", "mine", "scheme" or "shared"; Nothing = free.
    Public Function SourceOf(chord As KeyChord) As String
        If chord Is Nothing Then Return Nothing
        Dim t = chord.Text
        If FixedAction(t) IsNot Nothing Then Return "windows"
        Dim baseId As String = Nothing
        Dim hasBase = _base.TryGetValue(t, baseId)
        If hasBase Then
            Dim baseAction = _registry.Find(baseId)
            If baseAction IsNot Nothing AndAlso baseAction.IsHeld Then Return "held"
        End If
        If User.ContainsKey(t) Then Return If(User(t).Length = 0, Nothing, "user")
        If Buttons.ContainsKey(t) AndAlso _registry.Find(Buttons(t)) IsNot Nothing Then Return "button"
        If Mine.ContainsKey(t) AndAlso _registry.Find(Mine(t)) IsNot Nothing Then Return "mine"
        If Not hasBase Then Return Nothing
        Return If(Pairs(SharedKeys).Any(Function(p) p.Key = t), "shared", "scheme")
    End Function

    ' The action a chord runs (held ones included - the caller does nothing for them), or Nothing.
    Public Function Resolve(chord As KeyChord) As CommanderAction
        If chord Is Nothing Then Return Nothing
        Dim t = chord.Text
        Dim fixedId = FixedAction(t)
        If fixedId IsNot Nothing Then
            If t = "F10" AndAlso F10Quits AndAlso _scheme = KeyScheme.NortonDos Then Return _registry.Find("app.quit")
            Return _registry.Find(fixedId)
        End If
        Dim baseId As String = Nothing
        Dim hasBase = _base.TryGetValue(t, baseId)
        Dim baseAction = If(hasBase, _registry.Find(baseId), Nothing)
        If baseAction IsNot Nothing AndAlso baseAction.IsHeld Then Return baseAction
        Dim id As String = Nothing
        If User.TryGetValue(t, id) Then Return If(id.Length = 0, Nothing, _registry.Find(id))
        If Buttons.TryGetValue(t, id) Then
            Dim buttonAction = _registry.Find(id)
            If buttonAction IsNot Nothing Then Return buttonAction
        End If
        If Mine.TryGetValue(t, id) Then
            Dim mineAction = _registry.Find(id)
            If mineAction IsNot Nothing Then Return mineAction
        End If
        Return baseAction
    End Function

    ' True when the user took the key away from every action (it then does nothing at all).
    Public Function IsUnbound(chord As KeyChord) As Boolean
        Return chord IsNot Nothing AndAlso SourceOf(chord) Is Nothing AndAlso User.ContainsKey(chord.Text)
    End Function

    ' Every chord this map knows of, in the order a key list shows them.
    Private Function KnownChords() As IEnumerable(Of String)
        Return Pairs(Fixed).Select(Function(p) p.Key).Concat(User.Keys).Concat(Buttons.Keys).Concat(Mine.Keys).Concat(_base.Keys).Distinct()
    End Function

    ' The keys that run an action now.
    Public Function KeysFor(actionId As String) As List(Of KeyChord)
        Dim result As New List(Of KeyChord)()
        For Each chordText In KnownChords()
            Dim chord = KeyChord.Parse(chordText)
            Dim a = Resolve(chord)
            If a IsNot Nothing AndAlso a.Id = actionId Then result.Add(chord)
        Next
        Return result
    End Function

    ' The first key of an action, as menus and the command list show it ("" when it has none).
    Public Function KeyText(actionId As String) As String
        Dim keys = KeysFor(actionId)
        Return If(keys.Count = 0, "", keys(0).Text)
    End Function

    ' Gives a key to an action (or takes it from every action when actionId is ""). Refused keys,
    ' held keys and Windows keys are never given; a key another action owns is given only on replace.
    Public Function Assign(chordText As String, actionId As String, Optional replace As Boolean = False) As AssignResult
        Dim chord As KeyChord = Nothing
        If Not KeyChord.TryParse(chordText, chord) Then Return New AssignResult() With {.Outcome = AssignOutcome.Refused, .Reason = "refuse.inert"}
        ' A key may always go back to the action that has it by default (Ctrl+C to the clipboard copy).
        Dim reason = If(actionId.Length = 0 OrElse DefaultActionId(chord.Text) = actionId, ChordRules.Refusal(chord), ChordRules.UserRefusal(chord))
        If reason IsNot Nothing Then Return New AssignResult() With {.Outcome = AssignOutcome.Refused, .Reason = reason}
        If SourceOf(chord) = "held" Then Return New AssignResult() With {.Outcome = AssignOutcome.Held, .Reason = "refuse.held"}
        If actionId.Length > 0 Then
            Dim target = _registry.Find(actionId)
            If target Is Nothing OrElse target.IsHeld Then Return New AssignResult() With {.Outcome = AssignOutcome.Refused, .Reason = "refuse.inert"}
            Dim current = Resolve(chord)
            If current IsNot Nothing AndAlso current.Id <> actionId AndAlso Not replace Then
                Return New AssignResult() With {.Outcome = AssignOutcome.Taken, .Owner = current.Id, .Reason = "refuse.taken"}
            End If
        End If
        User(chord.Text) = actionId
        Return New AssignResult() With {.Outcome = AssignOutcome.Done}
    End Function

    ' ---- the Keys page (FILEDO-0468) --------------------------------------------------------------

    ' The action a chord runs when the user changed nothing: Windows, held, "mine", then the scheme.
    Public Function DefaultActionId(chordText As String) As String
        Dim fixedId = FixedAction(chordText)
        If fixedId IsNot Nothing Then Return fixedId
        Dim baseId As String = Nothing
        Dim baseAction = If(_base.TryGetValue(chordText, baseId), _registry.Find(baseId), Nothing)
        If baseAction IsNot Nothing AndAlso baseAction.IsHeld Then Return baseAction.Id
        Dim buttonId As String = Nothing
        If Buttons.TryGetValue(chordText, buttonId) AndAlso _registry.Find(buttonId) IsNot Nothing Then Return buttonId
        Dim mineId As String = Nothing
        If Mine.TryGetValue(chordText, mineId) AndAlso _registry.Find(mineId) IsNot Nothing Then Return mineId
        Return baseAction?.Id
    End Function

    ' The keys an action has without the user's own changes.
    Public Function DefaultKeysFor(actionId As String) As List(Of String)
        Return Pairs(Fixed).Select(Function(p) p.Key).Concat(Buttons.Keys).Concat(Mine.Keys).Concat(_base.Keys).Distinct().
            Where(Function(c) DefaultActionId(c) = actionId).ToList()
    End Function

    Public Function IsDefaultFor(actionId As String) As Boolean
        Return New HashSet(Of String)(KeysFor(actionId).Select(Function(c) c.Text), StringComparer.Ordinal).SetEquals(DefaultKeysFor(actionId))
    End Function

    ' Windows' keys stay where they are: they can be neither changed nor cleared.
    Public Shared Function IsFixedKey(chordText As String) As Boolean
        Return FixedAction(chordText) IsNot Nothing
    End Function

    ' Puts a key on an action; no own entry is kept for what is the default anyway.
    Private Sub Give(chordText As String, actionId As String)
        If DefaultActionId(chordText) = actionId Then
            User.Remove(chordText)
        Else
            User(chordText) = actionId
        End If
    End Sub

    ' Takes a key off an action: a key that is this action's by default is unbound, any other goes back
    ' to its own default.
    Public Sub Release(chordText As String, actionId As String)
        If IsFixedKey(chordText) Then Return
        If DefaultActionId(chordText) = actionId Then
            User(chordText) = ""
        Else
            User.Remove(chordText)
        End If
    End Sub

    ' Replaces one key of an action (oldChord Nothing: adds a key). A key another action owns is taken
    ' only with swap, and that action gets the old key back in exchange.
    Public Function Change(actionId As String, oldChord As String, newChord As String, Optional swap As Boolean = False) As AssignResult
        If oldChord IsNot Nothing AndAlso IsFixedKey(oldChord) Then oldChord = Nothing
        Dim chord As KeyChord = Nothing
        Dim ownerAction = If(KeyChord.TryParse(newChord, chord), Resolve(chord), Nothing)
        Dim result = Assign(newChord, actionId, swap)
        If result.Outcome <> AssignOutcome.Done Then Return result
        Give(chord.Text, actionId)
        If oldChord Is Nothing OrElse oldChord = chord.Text Then Return result
        If ownerAction IsNot Nothing AndAlso ownerAction.Id <> actionId Then
            Give(oldChord, ownerAction.Id)
        Else
            Release(oldChord, actionId)
        End If
        Return result
    End Function

    ' "Reset" of one action: its default keys come back and every key the user added to it is freed.
    Public Sub Reset(actionId As String)
        For Each chordText In User.Where(Function(p) p.Value = actionId).Select(Function(p) p.Key).ToList()
            User.Remove(chordText)
        Next
        For Each chordText In DefaultKeysFor(actionId)
            User.Remove(chordText)
        Next
    End Sub

    ' The F-key bar for the held modifiers: the scheme's F-keys with those modifiers; with none held
    ' plain F1 Help is omitted (F1 still opens Help from the keyboard and Help menu) and the Total
    ' Commander bar ends with Alt+F4. A held key's cell has no action.
    Public Function BarCells(modifiers As ModifierKeys) As List(Of BarCell)
        Dim names = If(_scheme = KeyScheme.TotalCommander, TotalCommanderBar, NortonDosBar).ToList()
        Dim cells As New List(Of BarCell)()
        For Each name In names
            If modifiers = ModifierKeys.None AndAlso name = "F1" Then Continue For
            cells.Add(Cell(KeyChord.FromKey(KeyChord.Parse(name).TriggerKey, modifiers)))
        Next
        If _scheme = KeyScheme.TotalCommander AndAlso modifiers = ModifierKeys.None Then cells.Add(Cell(KeyChord.Parse("Alt+F4")))
        ' No word twice on the bar: a later key of an action already shown (Norton F10 beside F9) shows its key only.
        Dim seen As New HashSet(Of String)(StringComparer.Ordinal)
        For Each c In cells
            If c.Action IsNot Nothing AndAlso Not seen.Add(c.Action.Id) Then c.Action = Nothing
        Next
        Return cells
    End Function

    Private Function Cell(chord As KeyChord) As BarCell
        Dim a = Resolve(chord)
        Return New BarCell() With {.Chord = chord, .Action = If(a Is Nothing OrElse a.IsHeld, Nothing, a)}
    End Function

    ' ---- settings ---------------------------------------------------------------------------------

    Public Sub Load(file As SettingsStore.SettingsFile)
        Scheme = If(String.Equals(file.GetString(SchemeSetting), "nc", StringComparison.OrdinalIgnoreCase), KeyScheme.NortonDos, KeyScheme.TotalCommander)
        Dim typingValue As TypingMode
        Typing = If([Enum].TryParse(file.GetString(TypingSetting, "FollowScheme"), True, typingValue) AndAlso
                    [Enum].IsDefined(GetType(TypingMode), typingValue), typingValue, TypingMode.FollowScheme)
        F10Quits = file.GetFlag(F10QuitsSetting, False)
        ReadLayer(file.GetNode(UserSetting), User)
        ReadLayer(file.GetNode(MineSetting), Mine)
        If file.GetFlag(OfferedOnSetting, False) Then
            Dim offered As New Dictionary(Of String, String)(StringComparer.Ordinal)
            ReadLayer(file.GetNode(OfferedSetting), offered)
            For Each pair In offered
                Mine(pair.Key) = pair.Value
            Next
        End If
    End Sub

    ' A stored layer: chords read leniently and kept in canonical form; an inert chord is dropped.
    Private Shared Sub ReadLayer(node As JsonNode, layer As Dictionary(Of String, String))
        layer.Clear()
        Dim o = TryCast(node, JsonObject)
        If o Is Nothing Then Return
        For Each pair In o
            Dim canonical = KeyChord.Canonical(pair.Key)
            Dim value = TryCast(pair.Value, JsonValue)
            Dim id As String = Nothing
            If canonical Is Nothing OrElse value Is Nothing OrElse Not value.TryGetValue(id) Then Continue For
            layer(canonical) = id
        Next
    End Sub

    Public Sub Save(file As SettingsStore.SettingsFile)
        file.SetString(SchemeSetting, If(_scheme = KeyScheme.NortonDos, "nc", "tc"))
        file.SetString(TypingSetting, Typing.ToString())
        file.SetFlag(F10QuitsSetting, F10Quits)
        Dim o As New JsonObject()
        For Each pair In User.OrderBy(Function(p) p.Key, StringComparer.Ordinal)
            o(pair.Key) = JsonValue.Create(pair.Value)
        Next
        file.SetNode(UserSetting, o)
    End Sub
End Class
