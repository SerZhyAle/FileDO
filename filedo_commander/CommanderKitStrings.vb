Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports Sza.UiKit.Host

' The kit's own words for Commander's Settings window (FILEDO-0465), backed by Sza.UiKit.Host.KitDefaultStrings
' over the one shared language value (SharedPrefs.Language). KitChrome keeps only the 24 rows where Commander
' wording differs from the kit defaults in at least one of en | ru | uk | de | fr; the remaining 37 identical
' rows (including nothing_selected) delegate directly to KitDefaultStrings.
Public NotInheritable Partial Class CommanderKitStrings
    Implements IKitStrings
    Implements IKitRailStrings
    Implements IKitDetailsStrings

    Private ReadOnly _defaults As New KitDefaultStrings(Function() SharedPrefs.Language(), Nothing, Nothing)

    ' Commander overrides across all 5 FileDO languages: en | ru | uk | de | fr.
    Private Shared ReadOnly KitChrome As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"search", {"Search", "Поиск", "Пошук", "Suchen", "Rechercher"}},
        {"loading", {"Loading..", "Загрузка..", "Завантаження..", "Laden..", "Chargement.."}},
        {"ok", {"OK", "ОК", "ОК", "OK", "OK"}},
        {"expand_all", {"Expand all", "Развернуть все", "Розгорнути все", "Alle erweitern", "Tout développer"}},
        {"collapse_all", {"Collapse all", "Свернуть все", "Згорнути все", "Alle reduzieren", "Tout réduire"}},
        {"command_failed", {"Action failed.", "Не удалось выполнить действие.", "Не вдалося виконати дію.", "Aktion fehlgeschlagen.", "L'action a échoué."}},
        {"page_help_tip", {"Page help (F1)", "Справка по странице (F1)", "Довідка сторінки (F1)", "Seitenhilfe (F1)", "Aide de la page (F1)"}},
        {"search_prompt", {"Search (Ctrl+F)", "Поиск (Ctrl+F)", "Пошук (Ctrl+F)", "Suche (Strg+F)", "Rechercher (Ctrl+F)"}},
        {"opens_window_tip", {"Opens window ""{0}""", "Открывает окно «{0}»", "Відкриває вікно «{0}»", "Öffnet Fenster " & ChrW(&H201E) & "{0}" & ChrW(&H201C), "Ouvre la fenêtre « {0} »"}},
        {"change_shortcut", {"Change..", "Изменить..", "Змінити..", "Ändern..", "Modifier.."}},
        {"press_chord", {"Press key combination..", "Нажмите сочетание клавиш..", "Натисніть комбінацію клавіш..", "Tastenkombination drücken..", "Appuyez sur une combinaison.."}},
        {"clear", {"Clear", "Очистить", "Очистити", "Leeren", "Effacer"}},
        {"open_in_explorer", {"Open in Explorer", "Открыть в Проводнике", "Відкрити у Провіднику", "Im Explorer öffnen", "Ouvrir dans l'Explorateur"}},
        {"value_not_understood", {"Value not understood", "Значение не распознано", "Значення не розпізнано", "Wert nicht erkannt", "Valeur non reconnue"}},
        {"selected_count", {"Selected {0} of {1}", "Выбрано {0} из {1}", "Вибрано {0} із {1}", "{0} von {1} ausgewählt", "{0} sur {1} sélectionné(s)"}},
        {"selected_items", {"Selected items: {0}", "Выбрано элементов: {0}", "Вибрано елементів: {0}", "Ausgewählte Elemente: {0}", "Éléments sélectionnés : {0}"}},
        {"load_failed", {"Could not load the list.", "Не удалось загрузить список.", "Не вдалося завантажити список.", "Liste konnte nicht geladen werden.", "Impossible de charger la liste."}},
        {"view_tiles", {"Tiles", "Плитка", "Плитка", "Kacheln", "Mosaïque"}},
        {"step_of", {"Step {0} of {1}", "Шаг {0} из {1}", "Крок {0} із {1}", "Schritt {0} von {1}", "Étape {0} sur {1}"}},
        {"secret_repeat", {"Repeat value", "Повторите ввод", "Повторіть введення", "Eingabe wiederholen", "Répéter la saisie"}},
        {"secret_mismatch", {"Values do not match.", "Значения не совпадают.", "Значення не збігаються.", "Werte stimmen nicht überein.", "Les valeurs ne correspondent pas."}},
        {"expires_in", {"Valid for {0}", "Действует ещё {0}", "Діє ще {0}", "Noch gültig: {0}", "Valide encore {0}"}},
        {"rail_resize", {"Resize the section list", "Изменить ширину списка разделов", "Змінити ширину списку розділів", "Breite der Bereichsliste ändern", "Redimensionner la liste des sections"}},
        {"details_resize", {"Resize the details pane", "Изменить ширину панели сведений", "Змінити ширину панелі відомостей", "Breite des Detailbereichs ändern", "Redimensionner le volet des détails"}}
    }

    Private Shared ReadOnly DefaultChromeKeys As String() = {
        "Help", "More", "Close", "Cancel", "Apply", "Retry", "Reset",
        "Browse", "Copy", "Columns", "NothingFound", "OpensWindow", "Pending",
        "ClearSearch", "NavigationName", "OptionalStep", "SecretSet", "PathNotFound",
        "RevertDraft", "StateOff", "StateBroken", "StateRestricted", "Refresh", "Filter",
        "NothingSelected", "DetailsPane", "ViewDetails", "ViewCompact",
        "Save", "Back", "Next", "Finish", "Skip", "SaveToFile", "Checking",
        "SecretTooShort", "Copied"
    }

    ' Every override row has five non-empty words and every delegated key exists in KitDefaultStrings (the self-test reads it).
    Friend Shared Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        For Each pair In KitChrome
            If pair.Value.Length <> 5 OrElse pair.Value.Any(Function(v) String.IsNullOrWhiteSpace(v)) Then result.Add("kit: " & pair.Key)
        Next
        For Each key In DefaultChromeKeys
            For Each lang In SharedPrefs.Languages
                If Not KitDefaultStrings.HasKey(lang, key) Then result.Add("kit default: " & lang & "/" & key)
            Next
        Next
        Return result
    End Function

    Private Shared Function LangIndex() As Integer
        Select Case SharedPrefs.Language()
            Case "ru" : Return 1
            Case "uk" : Return 2
            Case "de" : Return 3
            Case "fr" : Return 4
            Case Else : Return 0
        End Select
    End Function

    Private Shared Function K(id As String) As String
        Dim row As String() = Nothing
        If KitChrome.TryGetValue(id, row) Then
            Dim idx = LangIndex()
            If idx >= 0 AndAlso idx < row.Length Then Return row(idx)
            Return row(0)
        End If
        Return id
    End Function

    Private Shared Function KF(id As String, ParamArray args As Object()) As String
        Return String.Format(CultureInfo.CurrentCulture, K(id), args)
    End Function

    Public ReadOnly Property Search As String Implements IKitStrings.Search
        Get
            Return K("search")
        End Get
    End Property

    Public ReadOnly Property Help As String Implements IKitStrings.Help
        Get
            Return _defaults.Help
        End Get
    End Property

    Public ReadOnly Property More As String Implements IKitStrings.More
        Get
            Return _defaults.More
        End Get
    End Property

    Public ReadOnly Property Loading As String Implements IKitStrings.Loading
        Get
            Return K("loading")
        End Get
    End Property

    Public ReadOnly Property Close As String Implements IKitStrings.Close
        Get
            Return _defaults.Close
        End Get
    End Property

    Public ReadOnly Property Cancel As String Implements IKitStrings.Cancel
        Get
            Return _defaults.Cancel
        End Get
    End Property

    Public ReadOnly Property Ok As String Implements IKitStrings.Ok
        Get
            Return K("ok")
        End Get
    End Property

    Public ReadOnly Property Apply As String Implements IKitStrings.Apply
        Get
            Return _defaults.Apply
        End Get
    End Property

    Public ReadOnly Property Retry As String Implements IKitStrings.Retry
        Get
            Return _defaults.Retry
        End Get
    End Property

    Public ReadOnly Property Reset As String Implements IKitStrings.Reset
        Get
            Return _defaults.Reset
        End Get
    End Property

    Public ReadOnly Property ExpandAll As String Implements IKitStrings.ExpandAll
        Get
            Return K("expand_all")
        End Get
    End Property

    Public ReadOnly Property CollapseAll As String Implements IKitStrings.CollapseAll
        Get
            Return K("collapse_all")
        End Get
    End Property

    Public ReadOnly Property Browse As String Implements IKitStrings.Browse
        Get
            Return _defaults.Browse
        End Get
    End Property

    Public ReadOnly Property Copy As String Implements IKitStrings.Copy
        Get
            Return _defaults.Copy
        End Get
    End Property

    Public ReadOnly Property Columns As String Implements IKitStrings.Columns
        Get
            Return _defaults.Columns
        End Get
    End Property

    Public ReadOnly Property NothingFound As String Implements IKitStrings.NothingFound
        Get
            Return _defaults.NothingFound
        End Get
    End Property

    Public ReadOnly Property OpensWindow As String Implements IKitStrings.OpensWindow
        Get
            Return _defaults.OpensWindow
        End Get
    End Property

    Public ReadOnly Property Pending As String Implements IKitStrings.Pending
        Get
            Return _defaults.Pending
        End Get
    End Property

    Public ReadOnly Property CommandFailed As String Implements IKitStrings.CommandFailed
        Get
            Return K("command_failed")
        End Get
    End Property

    Public ReadOnly Property PageHelpTip As String Implements IKitStrings.PageHelpTip
        Get
            Return K("page_help_tip")
        End Get
    End Property

    Public ReadOnly Property SearchPrompt As String Implements IKitStrings.SearchPrompt
        Get
            Return K("search_prompt")
        End Get
    End Property

    Public ReadOnly Property ClearSearch As String Implements IKitStrings.ClearSearch
        Get
            Return _defaults.ClearSearch
        End Get
    End Property

    Public ReadOnly Property NavigationName As String Implements IKitStrings.NavigationName
        Get
            Return _defaults.NavigationName
        End Get
    End Property

    ' The accessible name of the kit's rail handle (SETTINGS-NAVIGATION section 2 rule 8).
    Public ReadOnly Property RailResizeName As String Implements IKitRailStrings.RailResizeName
        Get
            Return K("rail_resize")
        End Get
    End Property

    ' The accessible name of the border between a kit list and its details pane.
    Public ReadOnly Property DetailsResizeName As String Implements IKitDetailsStrings.DetailsResizeName
        Get
            Return K("details_resize")
        End Get
    End Property

    Public Function OpensWindowTip(windowTitle As String) As String Implements IKitStrings.OpensWindowTip
        Return KF("opens_window_tip", windowTitle)
    End Function

    Public ReadOnly Property OptionalStep As String Implements IKitStrings.OptionalStep
        Get
            Return _defaults.OptionalStep
        End Get
    End Property

    Public ReadOnly Property ChangeShortcut As String Implements IKitStrings.ChangeShortcut
        Get
            Return K("change_shortcut")
        End Get
    End Property

    Public ReadOnly Property PressChord As String Implements IKitStrings.PressChord
        Get
            Return K("press_chord")
        End Get
    End Property

    Public ReadOnly Property SecretSet As String Implements IKitStrings.SecretSet
        Get
            Return _defaults.SecretSet
        End Get
    End Property

    Public ReadOnly Property Clear As String Implements IKitStrings.Clear
        Get
            Return K("clear")
        End Get
    End Property

    Public ReadOnly Property OpenInExplorer As String Implements IKitStrings.OpenInExplorer
        Get
            Return K("open_in_explorer")
        End Get
    End Property

    Public ReadOnly Property PathNotFound As String Implements IKitStrings.PathNotFound
        Get
            Return _defaults.PathNotFound
        End Get
    End Property

    Public ReadOnly Property ValueNotUnderstood As String Implements IKitStrings.ValueNotUnderstood
        Get
            Return K("value_not_understood")
        End Get
    End Property

    Public ReadOnly Property RevertDraft As String Implements IKitStrings.RevertDraft
        Get
            Return _defaults.RevertDraft
        End Get
    End Property

    Public ReadOnly Property StateOff As String Implements IKitStrings.StateOff
        Get
            Return _defaults.StateOff
        End Get
    End Property

    Public ReadOnly Property StateBroken As String Implements IKitStrings.StateBroken
        Get
            Return _defaults.StateBroken
        End Get
    End Property

    Public ReadOnly Property StateRestricted As String Implements IKitStrings.StateRestricted
        Get
            Return _defaults.StateRestricted
        End Get
    End Property

    Public ReadOnly Property Refresh As String Implements IKitStrings.Refresh
        Get
            Return _defaults.Refresh
        End Get
    End Property

    Public ReadOnly Property Filter As String Implements IKitStrings.Filter
        Get
            Return _defaults.Filter
        End Get
    End Property

    Public Function SelectedCount(selected As Integer, total As Integer) As String Implements IKitStrings.SelectedCount
        Return KF("selected_count", selected, total)
    End Function

    Public ReadOnly Property NothingSelected As String Implements IKitStrings.NothingSelected
        Get
            Return _defaults.NothingSelected
        End Get
    End Property

    Public Function SelectedItems(count As Integer) As String Implements IKitStrings.SelectedItems
        Return KF("selected_items", count)
    End Function

    Public ReadOnly Property LoadFailed As String Implements IKitStrings.LoadFailed
        Get
            Return K("load_failed")
        End Get
    End Property

    Public ReadOnly Property DetailsPane As String Implements IKitStrings.DetailsPane
        Get
            Return _defaults.DetailsPane
        End Get
    End Property

    Public ReadOnly Property ViewDetails As String Implements IKitStrings.ViewDetails
        Get
            Return _defaults.ViewDetails
        End Get
    End Property

    Public ReadOnly Property ViewCompact As String Implements IKitStrings.ViewCompact
        Get
            Return _defaults.ViewCompact
        End Get
    End Property

    Public ReadOnly Property ViewTiles As String Implements IKitStrings.ViewTiles
        Get
            Return K("view_tiles")
        End Get
    End Property

    Public ReadOnly Property Save As String Implements IKitStrings.Save
        Get
            Return _defaults.Save
        End Get
    End Property

    Public ReadOnly Property Back As String Implements IKitStrings.Back
        Get
            Return _defaults.Back
        End Get
    End Property

    Public ReadOnly Property [Next] As String Implements IKitStrings.[Next]
        Get
            Return _defaults.[Next]
        End Get
    End Property

    Public ReadOnly Property Finish As String Implements IKitStrings.Finish
        Get
            Return _defaults.Finish
        End Get
    End Property

    Public ReadOnly Property Skip As String Implements IKitStrings.Skip
        Get
            Return _defaults.Skip
        End Get
    End Property

    Public Function StepOf(index As Integer, count As Integer) As String Implements IKitStrings.StepOf
        Return KF("step_of", index, count)
    End Function

    Public ReadOnly Property SaveToFile As String Implements IKitStrings.SaveToFile
        Get
            Return _defaults.SaveToFile
        End Get
    End Property

    Public ReadOnly Property Checking As String Implements IKitStrings.Checking
        Get
            Return _defaults.Checking
        End Get
    End Property

    Public ReadOnly Property SecretRepeat As String Implements IKitStrings.SecretRepeat
        Get
            Return K("secret_repeat")
        End Get
    End Property

    Public ReadOnly Property SecretMismatch As String Implements IKitStrings.SecretMismatch
        Get
            Return K("secret_mismatch")
        End Get
    End Property

    Public Function SecretTooShort(minLength As Integer) As String Implements IKitStrings.SecretTooShort
        Return _defaults.SecretTooShort(minLength)
    End Function

    Public Function ExpiresIn(remaining As String) As String Implements IKitStrings.ExpiresIn
        Return KF("expires_in", remaining)
    End Function

    Public ReadOnly Property Copied As String Implements IKitStrings.Copied
        Get
            Return _defaults.Copied
        End Get
    End Property

End Class
