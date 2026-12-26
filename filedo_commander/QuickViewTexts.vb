Option Strict On
Option Explicit On
Option Infer On

' FILEDO-0714 (M4 P07): Quick view words in FileDO's five languages (SharedPrefs.Languages).
' House style: plain "-" and "..", Russian "ё". {0}.. are filled by String.Format.
Public Module QuickViewTexts

    Public ReadOnly Keys As String() = {
        "qv.title", "qv.title.item", "qv.empty",
        "qv.kind.text", "qv.kind.hex", "qv.kind.picture", "qv.kind.zip", "qv.kind.folder",
        "qv.kind.facts", "qv.kind.unreadable", "qv.kind.missing", "qv.kind.virtual",
        "qv.loading", "qv.truncated.text", "qv.truncated.zip",
        "qv.zip.empty", "qv.zip.error", "qv.zip.summary",
        "qv.fallback.picture",
        "qv.folder.calc", "qv.folder.counting", "qv.folder.stop",
        "qv.folder.noFileDo", "qv.folder.stopped", "qv.folder.failed",
        "qv.folder.result", "qv.folder.incomplete",
        "qv.facts.name", "qv.facts.path", "qv.facts.kind", "qv.facts.size",
        "qv.facts.modified", "qv.facts.created", "qv.facts.attributes",
        "qv.facts.encoding", "qv.facts.dimensions", "qv.facts.note",
        "qv.facts.unreadable", "qv.facts.missing", "qv.facts.virtual", "qv.facts.otherArchive",
        "qv.facts.readonly", "qv.facts.hidden", "qv.facts.system", "qv.facts.archive", "qv.facts.directory",
        "qv.attr.none", "qv.close", "qv.window.hint", "qv.panel.waiting",
        "qv.facts.heldBy", "qv.facts.version", "qv.facts.arch", "qv.facts.signature", "qv.facts.mark", "qv.facts.canRead", "qv.facts.canChange", "qv.facts.program", "qv.prog.reading", "qv.prog.unknown", "qv.prog.nobody", "qv.prog.partial", "qv.prog.more", "qv.prog.none", "qv.sig.valid", "qv.sig.notValid", "qv.sig.notSigned", "qv.mark.no", "qv.mark.yes", "qv.mark.zone0", "qv.mark.zone1", "qv.mark.zone2", "qv.mark.zone3", "qv.mark.zone4"
    }

    Friend ReadOnly Tables As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"en", {
            "Quick view", "Quick view - {0}", "Select a file or folder to preview.",
            "Text", "Hex", "Picture", "Zip archive", "Folder",
            "File facts", "Unreadable", "Missing", "Virtual item",
            "Loading preview..", "Preview shows the first {0}.", "Showing first {0} of {1} entries.",
            "Archive is empty.", "Could not read archive entries.", "{0} file(s), {1} folder(s), {2} uncompressed",
            "Picture preview unavailable - showing {0}.",
            "Count items and size (FileDO)", "Counting with FileDO..", "Stop",
            "FileDO CLI was not found.", "Counting stopped.", "Could not count folder contents.",
            "{0} file(s), {1} folder(s), {2}", "Incomplete ({0} unreadable)",
            "Name", "Path", "Type", "Size",
            "Modified", "Created", "Attributes",
            "Encoding", "Dimensions", "Status",
            "File cannot be opened for reading (locked or access denied).", "Item no longer exists on disk.", "Virtual item - preview works for local and share paths.", "Archive preview supports .zip files. Other archive kinds arrive later.",
            "read-only", "hidden", "system", "archive", "folder",
            "none", "Close", "Follows the active panel cursor. Press Esc or close to detach.", "Quick view follows the opposite panel cursor.",
            "Held by", "Version", "Architecture", "Signature", "Download mark", "Can read", "Can change", "Program", "Reading..", "Could not be read", "Nobody", "{0} - the list may be incomplete", "{0} and {1} more", "none", "Valid", "Not valid", "Not signed", "No", "Marked as downloaded", "Downloaded from this computer", "Downloaded from the local intranet", "Downloaded from a trusted site", "Downloaded from the Internet", "Downloaded from a restricted site"
        }},
        {"ru", {
            "Быстрый просмотр", "Быстрый просмотр - {0}", "Выберите файл или папку для просмотра.",
            "Текст", "Hex", "Изображение", "Архив zip", "Папка",
            "Сведения", "Не читается", "Нет на диске", "Виртуальный элемент",
            "Загрузка..", "Показаны первые {0}.", "Показаны первые {0} из {1} записей.",
            "Архив пуст.", "Не удалось прочитать содержимое архива.", "Файлов: {0}, папок: {1}, без сжатия: {2}",
            "Предпросмотр изображения недоступен - показано: {0}.",
            "Подсчитать элементы и размер (FileDO)", "Подсчёт через FileDO..", "Стоп",
            "FileDO CLI не найден.", "Подсчёт остановлен.", "Не удалось подсчитать содержимое папки.",
            "Файлов: {0}, папок: {1}, {2}", "Неполный результат (не прочитано: {0})",
            "Имя", "Путь", "Тип", "Размер",
            "Изменён", "Создан", "Атрибуты",
            "Кодировка", "Размеры", "Статус",
            "Не удалось открыть файл для чтения (занят или нет доступа).", "Элемент больше не существует на диске.", "Виртуальный элемент - просмотр доступен для локальных и сетевых путей.", "Предпросмотр архивов поддерживает только .zip. Другие форматы появятся позже.",
            "только чтение", "скрытый", "системный", "архивный", "папка",
            "нет", "Закрыть", "Следует за курсором активной панели. Нажмите Esc или закройте окно.", "Быстрый просмотр следует за курсором соседней панели.",
            "Занят программой", "Версия", "Архитектура", "Подпись", "Метка загрузки", "Могут читать", "Могут изменять", "Программа", "Читается..", "Не удалось прочитать", "Никем", "{0} - список может быть неполным", "{0} и ещё {1}", "нет", "Действительна", "Недействительна", "Не подписан", "Нет", "Отмечен как загруженный", "Загружен с этого компьютера", "Загружен из локальной сети", "Загружен с надёжного сайта", "Загружен из Интернета", "Загружен с сайта с ограничениями"
        }},
        {"uk", {
            "Швидкий перегляд", "Швидкий перегляд - {0}", "Виберіть файл або теку для перегляду.",
            "Текст", "Hex", "Зображення", "Архів zip", "Тека",
            "Відомості", "Не читається", "Немає на диску", "Віртуальний елемент",
            "Завантаження..", "Показано перші {0}.", "Показано перші {0} із {1} записів.",
            "Архів порожній.", "Не вдалося прочитати вміст архіву.", "Файлів: {0}, тек: {1}, без стиснення: {2}",
            "Перегляд зображення недоступний - показано: {0}.",
            "Підрахувати елементи й розмір (FileDO)", "Підрахунок через FileDO..", "Стоп",
            "FileDO CLI не знайдено.", "Підрахунок зупинено.", "Не вдалося підрахувати вміст теки.",
            "Файлів: {0}, тек: {1}, {2}", "Неповний результат (не прочитано: {0})",
            "Ім'я", "Шлях", "Тип", "Розмір",
            "Змінено", "Створено", "Атрибути",
            "Кодування", "Розміри", "Статус",
            "Не вдалося відкрити файл для читання (зайнятий або немає доступу).", "Елемент більше не існує на диску.", "Віртуальний елемент - перегляд доступний для локальних і мережевих шляхів.", "Перегляд архівів підтримує лише .zip. Інші формати з'являться пізніше.",
            "лише читання", "прихований", "системний", "архівний", "тека",
            "немає", "Закрити", "Слідує за курсором активної панелі. Натисніть Esc або закрийте вікно.", "Швидкий перегляд слідує за курсором сусідньої панелі.",
            "Зайнятий програмою", "Версія", "Архітектура", "Підпис", "Мітка завантаження", "Можуть читати", "Можуть змінювати", "Програма", "Читається..", "Не вдалося прочитати", "Ніким", "{0} - список може бути неповним", "{0} і ще {1}", "немає", "Дійсний", "Недійсний", "Не підписаний", "Немає", "Позначений як завантажений", "Завантажений з цього комп'ютера", "Завантажений з локальної мережі", "Завантажений з надійного сайту", "Завантажений з Інтернету", "Завантажений із сайту з обмеженнями"
        }},
        {"de", {
            "Schnellansicht", "Schnellansicht - {0}", "Datei oder Ordner für die Vorschau wählen.",
            "Text", "Hex", "Bild", "Zip-Archiv", "Ordner",
            "Eigenschaften", "Nicht lesbar", "Fehlt", "Virtuelles Element",
            "Vorschau wird geladen..", "Vorschau zeigt die ersten {0}.", "Zeige erste {0} von {1} Einträgen.",
            "Das Archiv ist leer.", "Archivinhalte konnten nicht gelesen werden.", "{0} Datei(en), {1} Ordner, {2} unkomprimiert",
            "Bildvorschau nicht verfügbar - zeige {0}.",
            "Elemente und Größe zählen (FileDO)", "Zählung mit FileDO..", "Stopp",
            "FileDO CLI wurde nicht gefunden.", "Zählung gestoppt.", "Ordnerinhalt konnte nicht gezählt werden.",
            "{0} Datei(en), {1} Ordner, {2}", "Unvollständig ({0} nicht lesbar)",
            "Name", "Pfad", "Typ", "Größe",
            "Geändert", "Erstellt", "Attribute",
            "Kodierung", "Abmessungen", "Status",
            "Datei kann nicht gelesen werden (gesperrt oder Zugriff verweigert).", "Element ist nicht mehr auf dem Datenträger vorhanden.", "Virtuelles Element - Vorschau nur für lokale und Freigabepfade.", "Die Archivvorschau unterstützt .zip-Dateien. Weitere Formate folgen später.",
            "schreibgeschützt", "versteckt", "system", "archiv", "ordner",
            "keine", "Schließen", "Folgt dem Cursor im aktiven Panel. Esc oder Schließen trennt die Ansicht.", "Die Schnellansicht folgt dem Cursor im gegenüberliegenden Panel.",
            "Verwendet von", "Version", "Architektur", "Signatur", "Download-Markierung", "Lesen dürfen", "Ändern dürfen", "Programm", "Wird gelesen..", "Konnte nicht gelesen werden", "Niemand", "{0} - die Liste ist eventuell unvollständig", "{0} und {1} weitere", "keine", "Gültig", "Ungültig", "Nicht signiert", "Nein", "Als heruntergeladen markiert", "Von diesem Computer heruntergeladen", "Aus dem lokalen Intranet heruntergeladen", "Von einer vertrauenswürdigen Site heruntergeladen", "Aus dem Internet heruntergeladen", "Von einer eingeschränkten Site heruntergeladen"
        }},
        {"fr", {
            "Aperçu rapide", "Aperçu rapide - {0}", "Sélectionnez un fichier ou un dossier à afficher.",
            "Texte", "Hex", "Image", "Archive zip", "Dossier",
            "Infos", "Illisible", "Introuvable", "Élément virtuel",
            "Chargement de l'aperçu..", "L'aperçu affiche les premiers {0}.", "Affichage des {0} premières entrées sur {1}.",
            "L'archive est vide.", "Impossible de lire le contenu de l'archive.", "{0} fichier(s), {1} dossier(s), {2} décompressé",
            "Aperçu d'image indisponible - affichage : {0}.",
            "Compter les éléments et la taille (FileDO)", "Calcul avec FileDO..", "Arrêter",
            "FileDO CLI est introuvable.", "Calcul arrêté.", "Impossible de calculer le contenu du dossier.",
            "{0} fichier(s), {1} dossier(s), {2}", "Incomplet ({0} illisible(s))",
            "Nom", "Chemin", "Type", "Taille",
            "Modifié", "Créé", "Attributs",
            "Encodage", "Dimensions", "Statut",
            "Impossible d'ouvrir le fichier en lecture (verrouillé ou accès refusé).", "L'élément n'existe plus sur le disque.", "Élément virtuel - l'aperçu fonctionne pour les chemins locaux et réseau.", "L'aperçu d'archive prend en charge les fichiers .zip. Les autres formats suivront.",
            "lecture seule", "caché", "système", "archive", "dossier",
            "aucun", "Fermer", "Suit le curseur du panneau actif. Appuyez sur Échap ou fermez pour détacher.", "L'aperçu rapide suit le curseur du panneau opposé.",
            "Utilisé par", "Version", "Architecture", "Signature", "Marque de téléchargement", "Lecture autorisée", "Modification autorisée", "Programme", "Lecture..", "Lecture impossible", "Personne", "{0} - la liste est peut-être incomplète", "{0} et {1} de plus", "aucun", "Valide", "Non valide", "Non signé", "Non", "Marqué comme téléchargé", "Téléchargé depuis cet ordinateur", "Téléchargé depuis l'intranet local", "Téléchargé depuis un site de confiance", "Téléchargé depuis Internet", "Téléchargé depuis un site sensible"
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
                result.Add(lang & ": no quick view table")
                Continue For
            End If
            If table.Length <> Keys.Length Then result.Add(lang & ": " & table.Length & " quick view values for " & Keys.Length & " keys")
            For i = 0 To Math.Min(table.Length, Keys.Length) - 1
                If String.IsNullOrWhiteSpace(table(i)) Then result.Add(lang & ": " & Keys(i))
            Next
        Next
        Return result
    End Function
End Module
