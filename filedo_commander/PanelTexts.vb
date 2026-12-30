Option Strict On
Option Explicit On
Option Infer On

' The panels' own words (FILEDO-0401) in FileDO's five languages, by key; CommanderText.T reads
' them after its first table. House style: plain "-" and "..". {0}.. are filled by String.Format.
Public Module PanelTexts

    Public ReadOnly Keys As String() = {
        "btn.retry", "btn.up",
        "cmd.hotlist", "cmd.history", "cmd.size", "cmd.explorer", "cmd.reread", "cmd.path",
        "drive.bar", "drive.fixed", "drive.network", "drive.removable", "drive.cdrom", "drive.ram", "drive.other",
        "drive.notready", "drive.space", "drive.button", "drive.phoneButton",
        "fileDo.button", "fileDo.tip", "fileDo.window", "fileDo.disks", "fileDo.missing",
        "hed.title", "hed.name", "hed.folder", "hed.key", "hed.current", "hed.addentry", "hed.addsub", "hed.addsep",
        "hed.up", "hed.down", "hed.in", "hed.out", "hed.remove", "hed.ok", "hed.cancel", "hed.newsub", "hed.separator",
        "history.empty", "hotlist.empty", "hotlist.add", "hotlist.edit",
        "info.close", "info.counting", "info.size", "info.unreadable",
        "msg.waiting", "msg.noanswer", "msg.empty", "msg.noaccess", "msg.gone", "msg.invalid", "msg.network", "msg.notready", "msg.unreadable",
        "panel.active", "path.edit", "status.line", "status.name", "status.file.one", "status.file.many", "status.folder.one", "status.folder.many",
        "tab.new", "tab.close", "tab.lock", "tab.unlock", "tab.locked",
        "view.brief", "view.full", "view.thumbnails", "view.hidden", "view.stacked", "view.icons.none", "view.icons.standard", "view.icons.own"
    }

    Friend ReadOnly Tables As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"en", {
            "Retry", "Go up",
            "Hotlist", "Folder history", "Size of the selection", "Windows menu", "Read again", "Type a path",
            "Drives", "local disk", "network drive", "removable drive", "CD/DVD", "RAM disk", "drive",
            "not answering", "{0} free of {1}", "Drive {0}", "Phone {0}",
            "FileDO", "Open FileDO's window or its Disk Manager", "FileDO window", "Disk Manager", "FileDO is not found beside Commander",
            "Hotlist", "Name", "Folder", "Key", "This folder", "Add folder", "Add sub-menu", "Add separator",
            "Up", "Down", "Into sub-menu", "Out of sub-menu", "Remove", "OK", "Cancel", "New sub-menu", "separator",
            "No folders yet", "No entries yet", "Add this folder", "Edit hotlist..",
            "Close", "Counting..", "{0} ({1} bytes) in {2} files and {3} folders", "{0} could not be read.",
            "Waiting for {0}..", "{0} does not answer. A sleeping disk or a computer that is off can cause this.",
            "This folder is empty.", "No permission to open this folder.", "This folder is not there any more.", "This path is not valid.",
            "The network place cannot be reached.", "The drive is not ready.", "This folder cannot be read.",
            "active", "Path - click the free space to type a folder", "{0} of {1} in {2:N0} of {3:N0} {6}, {4:N0} of {5:N0} {7}", "Panel totals", "file", "files", "folder", "folders",
            "New tab", "Close tab", "Lock tab", "Unlock tab", "locked",
            "Brief view", "Full view", "Thumbnail view", "Hidden and system files", "Panels one above the other",
            "No icons", "Icons by file kind", "Each file's own icon"}},
        {"ru", {
            "Повторить", "Вверх",
            "Избранные папки", "История папок", "Размер выделенного", "Меню Windows", "Перечитать", "Ввести путь",
            "Диски", "локальный диск", "сетевой диск", "съёмный диск", "CD/DVD", "RAM-диск", "диск",
            "не отвечает", "свободно {0} из {1}", "Диск {0}", "Телефон {0}",
            "FileDO", "Открыть окно FileDO или его Диспетчер дисков", "Окно FileDO", "Диспетчер дисков", "FileDO не найден рядом с Commander",
            "Избранные папки", "Название", "Папка", "Клавиша", "Эта папка", "Добавить папку", "Добавить подменю", "Добавить разделитель",
            "Выше", "Ниже", "В подменю", "Из подменю", "Убрать", "OK", "Отмена", "Новое подменю", "разделитель",
            "Пока нет папок", "Пока пусто", "Добавить эту папку", "Изменить список..",
            "Закрыть", "Подсчёт..", "{0} ({1} байт) в {2} файлах и {3} папках", "Не удалось прочитать: {0}.",
            "Ждём ответа от {0}..", "{0} не отвечает. Так бывает, когда диск спит или компьютер выключен.",
            "Папка пуста.", "Нет прав на эту папку.", "Этой папки больше нет.", "Неверный путь.",
            "Сетевое место недоступно.", "Диск не готов.", "Папку не удалось прочитать.",
            "активная", "Путь - щёлкните по свободному месту, чтобы ввести папку", "{0} из {1}, файлов: {2:N0} из {3:N0}, папок: {4:N0} из {5:N0}", "Итоги панели", "файл", "файлов", "папка", "папок",
            "Новая вкладка", "Закрыть вкладку", "Закрепить вкладку", "Открепить вкладку", "закреплена",
            "Краткий вид", "Подробный вид", "Вид эскизов", "Скрытые и системные файлы", "Панели одна над другой",
            "Без значков", "Значки по типу файла", "Собственный значок каждого файла"}},
        {"uk", {
            "Повторити", "Угору",
            "Обрані теки", "Історія тек", "Розмір виділеного", "Меню Windows", "Перечитати", "Ввести шлях",
            "Диски", "локальний диск", "мережний диск", "знімний диск", "CD/DVD", "RAM-диск", "диск",
            "не відповідає", "вільно {0} з {1}", "Диск {0}", "Телефон {0}",
            "FileDO", "Відкрити вікно FileDO або його Диспетчер дисків", "Вікно FileDO", "Диспетчер дисків", "FileDO не знайдено поруч із Commander",
            "Обрані теки", "Назва", "Тека", "Клавіша", "Ця тека", "Додати теку", "Додати підменю", "Додати роздільник",
            "Вище", "Нижче", "У підменю", "З підменю", "Прибрати", "OK", "Скасувати", "Нове підменю", "роздільник",
            "Поки немає тек", "Поки порожньо", "Додати цю теку", "Змінити список..",
            "Закрити", "Підрахунок..", "{0} ({1} байт) у {2} файлах і {3} теках", "Не вдалося прочитати: {0}.",
            "Чекаємо відповіді від {0}..", "{0} не відповідає. Так буває, коли диск спить або комп'ютер вимкнено.",
            "Тека порожня.", "Немає прав на цю теку.", "Цієї теки більше немає.", "Неправильний шлях.",
            "Мережне місце недоступне.", "Диск не готовий.", "Теку не вдалося прочитати.",
            "активна", "Шлях - клацніть по вільному місцю, щоб ввести теку", "{0} з {1}, файлів: {2:N0} з {3:N0}, тек: {4:N0} з {5:N0}", "Підсумки панелі", "файл", "файлів", "тека", "тек",
            "Нова вкладка", "Закрити вкладку", "Закріпити вкладку", "Відкріпити вкладку", "закріплена",
            "Короткий вигляд", "Докладний вигляд", "Вигляд ескізів", "Приховані та системні файли", "Панелі одна над одною",
            "Без значків", "Значки за типом файлу", "Власний значок кожного файлу"}},
        {"de", {
            "Erneut", "Nach oben",
            "Hotlist", "Ordnerverlauf", "Größe der Auswahl", "Windows-Menü", "Neu einlesen", "Pfad eingeben",
            "Laufwerke", "lokaler Datenträger", "Netzlaufwerk", "Wechseldatenträger", "CD/DVD", "RAM-Disk", "Laufwerk",
            "antwortet nicht", "{0} frei von {1}", "Laufwerk {0}", "Telefon {0}",
            "FileDO", "FileDOs Fenster oder seine Datenträgerverwaltung öffnen", "FileDO-Fenster", "Datenträgerverwaltung", "FileDO liegt nicht neben Commander",
            "Hotlist", "Name", "Ordner", "Taste", "Dieser Ordner", "Ordner hinzufügen", "Untermenü hinzufügen", "Trennlinie hinzufügen",
            "Nach oben", "Nach unten", "Ins Untermenü", "Aus dem Untermenü", "Entfernen", "OK", "Abbrechen", "Neues Untermenü", "Trennlinie",
            "Noch keine Ordner", "Noch keine Einträge", "Diesen Ordner hinzufügen", "Hotlist bearbeiten..",
            "Schließen", "Wird gezählt..", "{0} ({1} Bytes) in {2} Dateien und {3} Ordnern", "{0} nicht lesbar.",
            "Warte auf {0}..", "{0} antwortet nicht. Ein schlafender Datenträger oder ein ausgeschalteter Computer kann die Ursache sein.",
            "Dieser Ordner ist leer.", "Keine Berechtigung für diesen Ordner.", "Diesen Ordner gibt es nicht mehr.", "Dieser Pfad ist ungültig.",
            "Der Netzwerkort ist nicht erreichbar.", "Das Laufwerk ist nicht bereit.", "Dieser Ordner lässt sich nicht lesen.",
            "aktiv", "Pfad - auf die freie Fläche klicken, um einen Ordner einzugeben", "{0} von {1} in {2:N0} von {3:N0} {6}, {4:N0} von {5:N0} {7}", "Summen des Felds", "Datei", "Dateien", "Ordner", "Ordnern",
            "Neuer Tab", "Tab schließen", "Tab sperren", "Tab entsperren", "gesperrt",
            "Kurzansicht", "Vollansicht", "Miniaturansicht", "Versteckte und Systemdateien", "Felder übereinander",
            "Keine Symbole", "Symbole nach Dateiart", "Eigenes Symbol jeder Datei"}},
        {"fr", {
            "Réessayer", "Remonter",
            "Favoris", "Historique des dossiers", "Taille de la sélection", "Menu Windows", "Relire", "Saisir un chemin",
            "Lecteurs", "disque local", "lecteur réseau", "lecteur amovible", "CD/DVD", "disque RAM", "lecteur",
            "ne répond pas", "{0} libres sur {1}", "Lecteur {0}", "Téléphone {0}",
            "FileDO", "Ouvrir la fenêtre de FileDO ou son Gestionnaire de disques", "Fenêtre FileDO", "Gestionnaire de disques", "FileDO est introuvable à côté de Commander",
            "Favoris", "Nom", "Dossier", "Touche", "Ce dossier", "Ajouter un dossier", "Ajouter un sous-menu", "Ajouter un séparateur",
            "Monter", "Descendre", "Dans le sous-menu", "Hors du sous-menu", "Retirer", "OK", "Annuler", "Nouveau sous-menu", "séparateur",
            "Aucun dossier pour l'instant", "Aucune entrée pour l'instant", "Ajouter ce dossier", "Modifier les favoris..",
            "Fermer", "Calcul..", "{0} ({1} octets) dans {2} fichiers et {3} dossiers", "{0} illisibles.",
            "En attente de {0}..", "{0} ne répond pas. Un disque en veille ou un ordinateur éteint peut en être la cause.",
            "Ce dossier est vide.", "Pas d'autorisation pour ce dossier.", "Ce dossier n'existe plus.", "Ce chemin n'est pas valide.",
            "L'emplacement réseau est injoignable.", "Le lecteur n'est pas prêt.", "Ce dossier ne peut pas être lu.",
            "actif", "Chemin - cliquez sur l'espace libre pour saisir un dossier", "{0} sur {1} dans {2:N0} sur {3:N0} {6}, {4:N0} sur {5:N0} {7}", "Totaux du panneau", "fichier", "fichiers", "dossier", "dossiers",
            "Nouvel onglet", "Fermer l'onglet", "Verrouiller l'onglet", "Déverrouiller l'onglet", "verrouillé",
            "Vue courte", "Vue complète", "Vue miniatures", "Fichiers cachés et système", "Panneaux l'un au-dessus de l'autre",
            "Sans icônes", "Icônes par type de fichier", "Icône propre à chaque fichier"}}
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
                result.Add(lang & ": no panel table")
                Continue For
            End If
            If table.Length <> Keys.Length Then result.Add(lang & ": " & table.Length & " panel values for " & Keys.Length & " keys")
            For i = 0 To Math.Min(table.Length, Keys.Length) - 1
                If String.IsNullOrWhiteSpace(table(i)) Then result.Add(lang & ": " & Keys(i))
            Next
        Next
        Return result
    End Function
End Module
