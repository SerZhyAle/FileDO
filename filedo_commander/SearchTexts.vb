Option Strict On
Option Explicit On
Option Infer On

' FILEDO-0716 (M4 P10): Search window words in FileDO's five languages (SharedPrefs.Languages).
' House style: plain "-" and "..", Russian "ё". {0}.. are filled by String.Format.
' Intentionally holds zero act.* entries for |4| actions (owned by P11 FILEDO-0717).
Public Module SearchTexts

    Public ReadOnly Keys As String() = {
        "search.title", "search.title.apart",
        "search.lbl.name", "search.lbl.places", "search.lbl.depth", "search.lbl.exclude",
        "search.lbl.size", "search.lbl.sizeTo", "search.lbl.date", "search.lbl.dateTo",
        "search.lbl.attrs", "search.lbl.attrsLegend", "search.lbl.text", "search.lbl.encoding",
        "search.opt.regex", "search.opt.caseSensitive", "search.opt.ignoreCase",
        "search.opt.zipNames", "search.opt.duplicates",
        "search.attr.hidden", "search.attr.system", "search.attr.readOnly", "search.attr.archive", "search.attr.dir",
        "search.enc.auto", "search.depth.unlimited",
        "search.btn.browse", "search.btn.start", "search.btn.stop", "search.btn.goToFolder", "search.btn.close",
        "search.col.name", "search.col.folder", "search.col.size", "search.col.date", "search.col.detail",
        "search.status.idle", "search.status.running", "search.status.done", "search.status.stopped",
        "search.status.truncated", "search.status.unreadable", "search.status.corruptZip",
        "search.err.noPlace", "search.err.badRegex", "search.err.badNumber", "search.err.badDate",
        "search.err.noFileDo", "search.err.failed",
        "search.detail.zip", "search.detail.dupGroup", "search.detail.dupKeep", "search.tip.places",
        "search.feedToList", "search.feedTabName",
        "search.saved.label", "search.saved.save", "search.saved.run", "search.saved.delete",
        "search.saved.namePrompt", "search.saved.savedNote", "search.opt.everything",
        "search.lbl.column", "search.col.any", "search.err.badColumnCondition", "search.err.badColumnValue"
    }

    Friend ReadOnly Tables As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"en", {
            "Search files", "Search files (separate window)",
            "Search for:", "Search in:", "Max depth:", "Exclude:",
            "Size from:", "to:", "Modified from:", "to:",
            "Attributes:", "(Any / On / Off)", "Find text:", "Encoding:",
            "Regex", "Case sensitive", "Ignore case",
            "Search in .zip", "Find duplicates (FileDO)",
            "Hidden", "System", "Read-only", "Archive", "Folders",
            "Auto", "Unlimited",
            "Browse..", "Start", "Stop", "Go to folder", "Close",
            "Name", "Folder", "Size", "Date", "Details",
            "Ready. Enter criteria and press Start.", "Searching.. scanned {0}, found {1}", "Done: {0} found ({1} scanned)", "Stopped: {0} found ({1} scanned)",
            "limit reached", "{0} unreadable", "{0} unreadable zip",
            "Enter at least one folder to search in.", "The regular expression is not valid.", "Enter a valid non-negative number.", "Enter dates as YYYY-MM-DD.",
            "FileDO CLI (filedo.exe) was not found.", "The search could not be completed.",
            "ZIP: {0}", "Group #{0}", "Group #{0} (keep)", "Separate multiple folders with semicolons (;)",
            "Feed to list", "Search: {0}",
            "Saved:", "Save", "Run", "Delete",
            "Saved search name", "Saved search '{0}'.", "Use Everything for name searches",
            "Column value:", "Any column", "Choose a valid column condition operator.", "Enter a value for the selected column condition."
        }},
        {"ru", {
            "Поиск файлов", "Поиск файлов (отдельное окно)",
            "Искать:", "Где искать:", "Глубина:", "Исключить:",
            "Размер от:", "до:", "Изменён от:", "до:",
            "Атрибуты:", "(Любой / Вкл / Выкл)", "Текст в файле:", "Кодировка:",
            "Рег. выр.", "С учётом регистра", "Без учёта регистра",
            "Искать в .zip", "Дубликаты (FileDO)",
            "Скрытый", "Системный", "Только чтение", "Архивный", "Папки",
            "Авто", "Без ограничений",
            "Обзор..", "Начать", "Стоп", "Перейти в папку", "Закрыть",
            "Имя", "Папка", "Размер", "Дата", "Подробности",
            "Готово. Укажите условия и нажмите Начать.", "Поиск.. просмотрено {0}, найдено {1}", "Готово: найдено {0} (просмотрено {1})", "Остановлено: найдено {0} (просмотрено {1})",
            "достигнут предел", "не прочитано: {0}", "повреждённых zip: {0}",
            "Укажите хотя бы одну папку для поиска.", "Некорректное регулярное выражение.", "Введите неотрицательное число.", "Укажите дату в формате ГГГГ-ММ-ДД.",
            "FileDO CLI (filedo.exe) не найден.", "Не удалось завершить поиск.",
            "ZIP: {0}", "Группа #{0}", "Группа #{0} (оставить)", "Разделяйте несколько папок точкой с запятой (;)",
            "На панель", "Поиск: {0}",
            "Сохранённые:", "Сохранить", "Запустить", "Удалить",
            "Имя сохранённого поиска", "Поиск '{0}' сохранён.", "Искать имена через Everything",
            "Значение столбца:", "Любой столбец", "Выберите корректное условие для столбца.", "Введите значение для выбранного условия столбца."
        }},
        {"uk", {
            "Пошук файлів", "Пошук файлів (окреме вікно)",
            "Шукати:", "Де шукати:", "Глибина:", "Виключити:",
            "Розмір від:", "до:", "Змінено від:", "до:",
            "Атрибути:", "(Будь-який / Увімк / Вимк)", "Текст у файлі:", "Кодування:",
            "Рег. вираз", "З урахуванням регістру", "Без урахування регістру",
            "Шукати в .zip", "Дублікати (FileDO)",
            "Прихований", "Системний", "Лише читання", "Архівний", "Теки",
            "Авто", "Без обмежень",
            "Огляд..", "Почати", "Стоп", "Перейти до теки", "Закрити",
            "Ім'я", "Тека", "Розмір", "Дата", "Деталі",
            "Готово. Вкажіть умови та натисніть Почати.", "Пошук.. переглянуто {0}, знайдено {1}", "Готово: знайдено {0} (переглянуто {1})", "Зупинено: знайдено {0} (переглянуто {1})",
            "досягнуто межі", "не прочитано: {0}", "пошкоджених zip: {0}",
            "Вкажіть щонайменше одну теку для пошуку.", "Некоректний регулярний вираз.", "Введіть невід'ємне число.", "Вкажіть дату у форматі РРРР-ММ-ДД.",
            "FileDO CLI (filedo.exe) не знайдено.", "Не вдалося завершити пошук.",
            "ZIP: {0}", "Група #{0}", "Група #{0} (лишити)", "Розділяйте кілька тек крапкою з комою (;)",
            "На панель", "Пошук: {0}",
            "Збережені:", "Зберегти", "Запустити", "Видалити",
            "Назва збереженого пошуку", "Пошук '{0}' збережено.", "Шукати назви через Everything",
            "Значення стовпця:", "Будь-який стовпець", "Виберіть коректну умову для стовпця.", "Введіть значення для вибраної умови стовпця."
        }},
        {"de", {
            "Dateien suchen", "Dateien suchen (eigenes Fenster)",
            "Suchen nach:", "Suchen in:", "Max. Tiefe:", "Ausschließen:",
            "Größe von:", "bis:", "Geändert von:", "bis:",
            "Attribute:", "(Alle / Ein / Aus)", "Text in Datei:", "Kodierung:",
            "Regex", "Groß-/Kleinschreibung", "Groß-/Klein ignorieren",
            "In .zip suchen", "Duplikate (FileDO)",
            "Versteckt", "System", "Schreibgeschützt", "Archiv", "Ordner",
            "Auto", "Unbegrenzt",
            "Durchsuchen..", "Start", "Stopp", "Zum Ordner", "Schließen",
            "Name", "Ordner", "Größe", "Datum", "Details",
            "Bereit. Kriterien eingeben und Start drücken.", "Suche.. {0} geprüft, {1} gefunden", "Fertig: {0} gefunden ({1} geprüft)", "Gestoppt: {0} gefunden ({1} geprüft)",
            "Limit erreicht", "{0} nicht lesbar", "{0} defekte zip",
            "Mindestens einen Suchordner angeben.", "Der reguläre Ausdruck ist ungültig.", "Geben Sie eine Zahl >= 0 ein.", "Datum als JJJJ-MM-TT eingeben.",
            "FileDO CLI (filedo.exe) wurde nicht gefunden.", "Die Suche konnte nicht abgeschlossen werden.",
            "ZIP: {0}", "Gruppe #{0}", "Gruppe #{0} (behalten)", "Mehrere Ordner mit Semikolon (;) trennen",
            "Anwenden", "Suche: {0}",
            "Gespeichert:", "Speichern", "Ausführen", "Löschen",
            "Name der gespeicherten Suche", "Suche '{0}' gespeichert.", "Everything für Namenssuchen verwenden",
            "Spaltenwert:", "Beliebige Spalte", "Wählen Sie einen gültigen Spaltenoperator.", "Geben Sie einen Wert für die Spaltenbedingung ein."
        }},
        {"fr", {
            "Rechercher des fichiers", "Rechercher des fichiers (fenêtre séparée)",
            "Rechercher :", "Dans :", "Profondeur :", "Exclure :",
            "Taille de :", "à :", "Modifié de :", "à :",
            "Attributs :", "(Tous / Oui / Non)", "Texte :", "Encodage :",
            "Regex", "Respecter la casse", "Ignorer la casse",
            "Rechercher dans .zip", "Doublons (FileDO)",
            "Caché", "Système", "Lecture seule", "Archive", "Dossiers",
            "Auto", "Illimitée",
            "Parcourir..", "Démarrer", "Arrêter", "Aller au dossier", "Fermer",
            "Nom", "Dossier", "Taille", "Date", "Détails",
            "Prêt. Saisissez les critères puis Démarrer.", "Recherche.. {0} analysé(s), {1} trouvé(s)", "Terminé : {0} trouvé(s) ({1} analysé(s))", "Arrêté : {0} trouvé(s) ({1} analysé(s))",
            "limite atteinte", "{0} illisible(s)", "{0} zip illisible(s)",
            "Indiquez au moins un dossier de recherche.", "L'expression régulière est invalide.", "Saisissez un nombre >= 0.", "Saisissez la date au format AAAA-MM-JJ.",
            "FileDO CLI (filedo.exe) est introuvable.", "La recherche n'a pas pu se terminer.",
            "ZIP : {0}", "Groupe #{0}", "Groupe #{0} (garder)", "Séparez plusieurs dossiers par des points-virgules ( ; )",
            "Afficher dans le panneau", "Recherche : {0}",
            "Enregistrées :", "Enregistrer", "Lancer", "Supprimer",
            "Nom de la recherche enregistrée", "Recherche '{0}' enregistrée.", "Utiliser Everything pour les noms",
            "Valeur de colonne :", "Toute colonne", "Choisissez un opérateur de colonne valide.", "Saisissez une valeur pour la condition de colonne."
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
                result.Add(lang & ": no search table")
                Continue For
            End If
            If table.Length <> Keys.Length Then result.Add(lang & ": " & table.Length & " search values for " & Keys.Length & " keys")
            For i = 0 To Math.Min(table.Length, Keys.Length) - 1
                If String.IsNullOrWhiteSpace(table(i)) Then result.Add(lang & ": " & Keys(i))
            Next
        Next
        Return result
    End Function
End Module
