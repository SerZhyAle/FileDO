Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports Sza.UiKit.Host

' The kit's own words for Commander's Settings window (FILEDO-0465): a copy of FileDO's window's kit
' words (filedo_wpf\FileDoKitStrings.vb) over the one shared language value (SharedPrefs.Language).
Public NotInheritable Partial Class CommanderKitStrings
    Implements IKitStrings
    Implements IKitRailStrings
    Implements IKitDetailsStrings

    ' Kit chrome translations across all 5 FileDO languages: en | ru | uk | de | fr.
    Private Shared ReadOnly KitChrome As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"search", {"Search", "Поиск", "Пошук", "Suchen", "Rechercher"}},
        {"help", {"Help", "Справка", "Довідка", "Hilfe", "Aide"}},
        {"more", {"More", "Ещё", "Ще", "Mehr", "Plus"}},
        {"loading", {"Loading..", "Загрузка..", "Завантаження..", "Laden..", "Chargement.."}},
        {"close", {"Close", "Закрыть", "Закрити", "Schließen", "Fermer"}},
        {"cancel", {"Cancel", "Отмена", "Скасувати", "Abbrechen", "Annuler"}},
        {"ok", {"OK", "ОК", "ОК", "OK", "OK"}},
        {"apply", {"Apply", "Применить", "Застосувати", "Übernehmen", "Appliquer"}},
        {"retry", {"Retry", "Повторить", "Повторити", "Wiederholen", "Réessayer"}},
        {"reset", {"Reset", "Сбросить", "Скинути", "Zurücksetzen", "Réinitialiser"}},
        {"expand_all", {"Expand all", "Развернуть все", "Розгорнути все", "Alle erweitern", "Tout développer"}},
        {"collapse_all", {"Collapse all", "Свернуть все", "Згорнути все", "Alle reduzieren", "Tout réduire"}},
        {"browse", {"Browse..", "Обзор..", "Огляд..", "Durchsuchen..", "Parcourir.."}},
        {"copy", {"Copy", "Копировать", "Копіювати", "Kopieren", "Copier"}},
        {"columns", {"Columns..", "Столбцы..", "Стовпці..", "Spalten..", "Colonnes.."}},
        {"nothing_found", {"Nothing found", "Ничего не найдено", "Нічого не знайдено", "Nichts gefunden", "Aucun résultat"}},
        {"opens_window", {"opens a window", "открывает окно", "відкриває вікно", "öffnet ein Fenster", "ouvre une fenêtre"}},
        {"pending", {"Not applied", "Не применено", "Не застосовано", "Nicht übernommen", "Non appliqué"}},
        {"command_failed", {"Action failed.", "Не удалось выполнить действие.", "Не вдалося виконати дію.", "Aktion fehlgeschlagen.", "L'action a échoué."}},
        {"page_help_tip", {"Page help (F1)", "Справка по странице (F1)", "Довідка сторінки (F1)", "Seitenhilfe (F1)", "Aide de la page (F1)"}},
        {"search_prompt", {"Search (Ctrl+F)", "Поиск (Ctrl+F)", "Пошук (Ctrl+F)", "Suche (Strg+F)", "Rechercher (Ctrl+F)"}},
        {"clear_search", {"Clear search", "Очистить поиск", "Очистити пошук", "Suche löschen", "Effacer la recherche"}},
        {"navigation_name", {"Sections", "Разделы", "Розділи", "Bereiche", "Sections"}},
        {"opens_window_tip", {"Opens window ""{0}""", "Открывает окно «{0}»", "Відкриває вікно «{0}»", "Öffnet Fenster " & ChrW(&H201E) & "{0}" & ChrW(&H201C), "Ouvre la fenêtre « {0} »"}},
        {"optional_step", {"optional", "необязательно", "необов'язково", "optional", "facultatif"}},
        {"change_shortcut", {"Change..", "Изменить..", "Змінити..", "Ändern..", "Modifier.."}},
        {"press_chord", {"Press key combination..", "Нажмите сочетание клавиш..", "Натисніть комбінацію клавіш..", "Tastenkombination drücken..", "Appuyez sur une combinaison.."}},
        {"secret_set", {"set", "задан", "задано", "gesetzt", "défini"}},
        {"clear", {"Clear", "Очистить", "Очистити", "Leeren", "Effacer"}},
        {"open_in_explorer", {"Open in Explorer", "Открыть в Проводнике", "Відкрити у Провіднику", "Im Explorer öffnen", "Ouvrir dans l'Explorateur"}},
        {"path_not_found", {"Path not found", "Путь не найден", "Шлях не знайдено", "Pfad nicht gefunden", "Chemin introuvable"}},
        {"value_not_understood", {"Value not understood", "Значение не распознано", "Значення не розпізнано", "Wert nicht erkannt", "Valeur non reconnue"}},
        {"revert_draft", {"Discard changes", "Отменить изменения", "Скасувати зміни", "Änderungen verwerfen", "Annuler les modifications"}},
        {"state_off", {"Off", "Выключено", "Вимкнено", "Aus", "Désactivé"}},
        {"state_broken", {"Error", "Ошибка", "Помилка", "Fehler", "Erreur"}},
        {"state_restricted", {"Restricted", "Ограничено", "Обмежено", "Eingeschränkt", "Restreint"}},
        {"refresh", {"Refresh", "Обновить", "Оновити", "Aktualisieren", "Actualiser"}},
        {"filter", {"Filter", "Фильтр", "Фільтр", "Filter", "Filtre"}},
        {"selected_count", {"Selected {0} of {1}", "Выбрано {0} из {1}", "Вибрано {0} із {1}", "{0} von {1} ausgewählt", "{0} sur {1} sélectionné(s)"}},
        {"nothing_selected", {"Nothing selected", "Ничего не выбрано", "Нічого не вибрано", "Nichts ausgewählt", "Aucune sélection"}},
        {"selected_items", {"Selected items: {0}", "Выбрано элементов: {0}", "Вибрано елементів: {0}", "Ausgewählte Elemente: {0}", "Éléments sélectionnés : {0}"}},
        {"load_failed", {"Could not load the list.", "Не удалось загрузить список.", "Не вдалося завантажити список.", "Liste konnte nicht geladen werden.", "Impossible de charger la liste."}},
        {"details_pane", {"Details", "Сведения", "Відомості", "Details", "Détails"}},
        {"view_details", {"Table", "Таблица", "Таблиця", "Tabelle", "Tableau"}},
        {"view_compact", {"List", "Список", "Список", "Liste", "Liste"}},
        {"view_tiles", {"Tiles", "Плитка", "Плитка", "Kacheln", "Mosaïque"}},
        {"save", {"Save", "Сохранить", "Зберегти", "Speichern", "Enregistrer"}},
        {"back", {"Back", "Назад", "Назад", "Zurück", "Précédent"}},
        {"next", {"Next", "Далее", "Далі", "Weiter", "Suivant"}},
        {"finish", {"Finish", "Готово", "Готово", "Fertig", "Terminer"}},
        {"skip", {"Skip", "Пропустить", "Пропустити", "Überspringen", "Ignorer"}},
        {"step_of", {"Step {0} of {1}", "Шаг {0} из {1}", "Крок {0} із {1}", "Schritt {0} von {1}", "Étape {0} sur {1}"}},
        {"save_to_file", {"Save to file..", "Сохранить в файл..", "Зберегти у файл..", "In Datei speichern..", "Enregistrer dans un fichier.."}},
        {"checking", {"Checking..", "Проверка..", "Перевірка..", "Prüfung..", "Vérification.."}},
        {"secret_repeat", {"Repeat value", "Повторите ввод", "Повторіть введення", "Eingabe wiederholen", "Répéter la saisie"}},
        {"secret_mismatch", {"Values do not match.", "Значения не совпадают.", "Значення не збігаються.", "Werte stimmen nicht überein.", "Les valeurs ne correspondent pas."}},
        {"secret_too_short", {"Minimum length: {0}.", "Минимальная длина: {0}.", "Мінімальна довжина: {0}.", "Mindestlänge: {0}.", "Longueur minimale : {0}."}},
        {"expires_in", {"Valid for {0}", "Действует ещё {0}", "Діє ще {0}", "Noch gültig: {0}", "Valide encore {0}"}},
        {"copied", {"Copied", "Скопировано", "Скопійовано", "Kopiert", "Copié"}},
        {"rail_resize", {"Resize the section list", "Изменить ширину списка разделов", "Змінити ширину списку розділів", "Breite der Bereichsliste ändern", "Redimensionner la liste des sections"}},
        {"details_resize", {"Resize the details pane", "Изменить ширину панели сведений", "Змінити ширину панелі відомостей", "Breite des Detailbereichs ändern", "Redimensionner le volet des détails"}}
    }

    ' Every row has five non-empty words (the self-test reads it).
    Friend Shared Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        For Each pair In KitChrome
            If pair.Value.Length <> 5 OrElse pair.Value.Any(Function(v) String.IsNullOrWhiteSpace(v)) Then result.Add("kit: " & pair.Key)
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
            Return K("help")
        End Get
    End Property

    Public ReadOnly Property More As String Implements IKitStrings.More
        Get
            Return K("more")
        End Get
    End Property

    Public ReadOnly Property Loading As String Implements IKitStrings.Loading
        Get
            Return K("loading")
        End Get
    End Property

    Public ReadOnly Property Close As String Implements IKitStrings.Close
        Get
            Return K("close")
        End Get
    End Property

    Public ReadOnly Property Cancel As String Implements IKitStrings.Cancel
        Get
            Return K("cancel")
        End Get
    End Property

    Public ReadOnly Property Ok As String Implements IKitStrings.Ok
        Get
            Return K("ok")
        End Get
    End Property

    Public ReadOnly Property Apply As String Implements IKitStrings.Apply
        Get
            Return K("apply")
        End Get
    End Property

    Public ReadOnly Property Retry As String Implements IKitStrings.Retry
        Get
            Return K("retry")
        End Get
    End Property

    Public ReadOnly Property Reset As String Implements IKitStrings.Reset
        Get
            Return K("reset")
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
            Return K("browse")
        End Get
    End Property

    Public ReadOnly Property Copy As String Implements IKitStrings.Copy
        Get
            Return K("copy")
        End Get
    End Property

    Public ReadOnly Property Columns As String Implements IKitStrings.Columns
        Get
            Return K("columns")
        End Get
    End Property

    Public ReadOnly Property NothingFound As String Implements IKitStrings.NothingFound
        Get
            Return K("nothing_found")
        End Get
    End Property

    Public ReadOnly Property OpensWindow As String Implements IKitStrings.OpensWindow
        Get
            Return K("opens_window")
        End Get
    End Property

    Public ReadOnly Property Pending As String Implements IKitStrings.Pending
        Get
            Return K("pending")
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
            Return K("clear_search")
        End Get
    End Property

    Public ReadOnly Property NavigationName As String Implements IKitStrings.NavigationName
        Get
            Return K("navigation_name")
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
            Return K("optional_step")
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
            Return K("secret_set")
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
            Return K("path_not_found")
        End Get
    End Property

    Public ReadOnly Property ValueNotUnderstood As String Implements IKitStrings.ValueNotUnderstood
        Get
            Return K("value_not_understood")
        End Get
    End Property

    Public ReadOnly Property RevertDraft As String Implements IKitStrings.RevertDraft
        Get
            Return K("revert_draft")
        End Get
    End Property

    Public ReadOnly Property StateOff As String Implements IKitStrings.StateOff
        Get
            Return K("state_off")
        End Get
    End Property

    Public ReadOnly Property StateBroken As String Implements IKitStrings.StateBroken
        Get
            Return K("state_broken")
        End Get
    End Property

    Public ReadOnly Property StateRestricted As String Implements IKitStrings.StateRestricted
        Get
            Return K("state_restricted")
        End Get
    End Property

    Public ReadOnly Property Refresh As String Implements IKitStrings.Refresh
        Get
            Return K("refresh")
        End Get
    End Property

    Public ReadOnly Property Filter As String Implements IKitStrings.Filter
        Get
            Return K("filter")
        End Get
    End Property

    Public Function SelectedCount(selected As Integer, total As Integer) As String Implements IKitStrings.SelectedCount
        Return KF("selected_count", selected, total)
    End Function

    Public ReadOnly Property NothingSelected As String Implements IKitStrings.NothingSelected
        Get
            Return K("nothing_selected")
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
            Return K("details_pane")
        End Get
    End Property

    Public ReadOnly Property ViewDetails As String Implements IKitStrings.ViewDetails
        Get
            Return K("view_details")
        End Get
    End Property

    Public ReadOnly Property ViewCompact As String Implements IKitStrings.ViewCompact
        Get
            Return K("view_compact")
        End Get
    End Property

    Public ReadOnly Property ViewTiles As String Implements IKitStrings.ViewTiles
        Get
            Return K("view_tiles")
        End Get
    End Property

    Public ReadOnly Property Save As String Implements IKitStrings.Save
        Get
            Return K("save")
        End Get
    End Property

    Public ReadOnly Property Back As String Implements IKitStrings.Back
        Get
            Return K("back")
        End Get
    End Property

    Public ReadOnly Property [Next] As String Implements IKitStrings.[Next]
        Get
            Return K("next")
        End Get
    End Property

    Public ReadOnly Property Finish As String Implements IKitStrings.Finish
        Get
            Return K("finish")
        End Get
    End Property

    Public ReadOnly Property Skip As String Implements IKitStrings.Skip
        Get
            Return K("skip")
        End Get
    End Property

    Public Function StepOf(index As Integer, count As Integer) As String Implements IKitStrings.StepOf
        Return KF("step_of", index, count)
    End Function

    Public ReadOnly Property SaveToFile As String Implements IKitStrings.SaveToFile
        Get
            Return K("save_to_file")
        End Get
    End Property

    Public ReadOnly Property Checking As String Implements IKitStrings.Checking
        Get
            Return K("checking")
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
        Return KF("secret_too_short", minLength)
    End Function

    Public Function ExpiresIn(remaining As String) As String Implements IKitStrings.ExpiresIn
        Return KF("expires_in", remaining)
    End Function

    Public ReadOnly Property Copied As String Implements IKitStrings.Copied
        Get
            Return K("copied")
        End Get
    End Property

End Class
