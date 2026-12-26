Option Strict On
Option Explicit On
Option Infer On

' FILEDO-0711 (M4 P08): Working list words in FileDO's five languages (SharedPrefs.Languages).
' House style: plain "-" and "..". {0}.. are filled by String.Format.
Public Module WorkingListTexts

    Public ReadOnly Keys As String() = {
        "wl.defaultName", "wl.missing", "wl.openFolder", "wl.save", "wl.saveAs", "wl.load",
        "wl.remove", "wl.clear", "wl.deleteSaved", "wl.empty", "wl.added", "wl.saved",
        "wl.loaded", "wl.noSaved", "wl.prompt.name", "wl.status.count", "wl.status.missing",
        "wl.drop.added", "wl.fromSelection"
    }

    Friend ReadOnly Tables As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"en", {
            "Working list", "missing", "Open item's folder", "Save working list", "Save working list to file..", "Open saved working list..",
            "Remove from list", "Clear working list", "Delete saved working list", "Working list is empty. Drop items here or press Ctrl+Shift+A.",
            "Added {0} item(s) to working list.", "Saved working list: {0}", "Opened working list: {0}", "No saved working lists yet.",
            "Working list name", "Working list: {0} item(s)", "{0} missing", "Added {0} to {1}", "Selection ({0})"
        }},
        {"ru", {
            "Рабочий список", "нет на диске", "Открыть папку элемента", "Сохранить рабочий список", "Сохранить рабочий список в файл..", "Открыть сохранённый список..",
            "Убрать из списка", "Очистить рабочий список", "Удалить сохранённый список", "Рабочий список пуст. Перетащите сюда элементы или нажмите Ctrl+Shift+A.",
            "Добавлено элементов в рабочий список: {0}.", "Рабочий список сохранён: {0}", "Рабочий список открыт: {0}", "Сохранённых рабочих списков пока нет.",
            "Имя рабочего списка", "Рабочий список: элементов {0}", "нет: {0}", "Добавлено ({0}) в {1}", "Выделение ({0})"
        }},
        {"uk", {
            "Робочий список", "немає на диску", "Відкрити теку елемента", "Зберегти робочий список", "Зберегти робочий список у файл..", "Відкрити збережений список..",
            "Прибрати зі списку", "Очистити робочий список", "Видалити збережений список", "Робочий список порожній. Перетягніть сюди елементи або натисніть Ctrl+Shift+A.",
            "Додано елементів до робочого списку: {0}.", "Робочий список збережено: {0}", "Робочий список відкрито: {0}", "Збережених робочих списків поки немає.",
            "Назва робочого списку", "Робочий список: елементів {0}", "немає: {0}", "Додано ({0}) до {1}", "Виділення ({0})"
        }},
        {"de", {
            "Arbeitsliste", "fehlt", "Ordner des Eintrags öffnen", "Arbeitsliste speichern", "Arbeitsliste in Datei speichern..", "Gespeicherte Arbeitsliste öffnen..",
            "Aus Liste entfernen", "Arbeitsliste leeren", "Gespeicherte Arbeitsliste löschen", "Die Arbeitsliste ist leer. Einträge hierher ziehen oder Strg+Umschalt+A drücken.",
            "{0} Eintrag/Einträge zur Arbeitsliste hinzugefügt.", "Arbeitsliste gespeichert: {0}", "Arbeitsliste geöffnet: {0}", "Noch keine gespeicherten Arbeitslisten.",
            "Name der Arbeitsliste", "Arbeitsliste: {0} Eintrag/Einträge", "{0} fehlt", "{0} zu {1} hinzugefügt", "Auswahl ({0})"
        }},
        {"fr", {
            "Liste de travail", "introuvable", "Ouvrir le dossier de l'élément", "Enregistrer la liste de travail", "Enregistrer la liste dans un fichier..", "Ouvrir une liste enregistrée..",
            "Retirer de la liste", "Vider la liste de travail", "Supprimer la liste enregistrée", "La liste de travail est vide. Déposez des éléments ici ou appuyez sur Ctrl+Maj+A.",
            "{0} élément(s) ajouté(s) à la liste de travail.", "Liste de travail enregistrée : {0}", "Liste de travail ouverte : {0}", "Aucune liste de travail enregistrée.",
            "Nom de la liste de travail", "Liste de travail : {0} élément(s)", "{0} introuvable(s)", "{0} ajouté(s) à {1}", "Sélection ({0})"
        }}
    }

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim index = Array.IndexOf(Keys, key)
        If index < 0 Then Return False
        Dim table As String() = Nothing
        If Not Tables.TryGetValue(lang, table) Then table = Tables("en")
        If index >= table.Length Then table = Tables("en")
        text = table(index)
        Return True
    End Function

    Friend Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim table As String() = Nothing
            If Not Tables.TryGetValue(lang, table) Then
                result.Add(lang & ": no working list table")
                Continue For
            End If
            If table.Length <> Keys.Length Then result.Add(lang & ": " & table.Length & " working list values for " & Keys.Length & " keys")
            For i = 0 To Math.Min(table.Length, Keys.Length) - 1
                If String.IsNullOrWhiteSpace(table(i)) Then result.Add(lang & ": " & Keys(i))
            Next
        Next
        Return result
    End Function
End Module
