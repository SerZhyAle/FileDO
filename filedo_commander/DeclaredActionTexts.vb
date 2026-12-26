Option Strict On
Option Explicit On
Option Infer On

' Five-language texts for APP-COMMANDS 0.9 section 13 (fileAction) confirmation dialogs,
' rule 13 switch-off refusals, and invocation error messages (FILEDO-1545).
' Registered in CommanderText.T and CommanderText.MissingTexts.
Public Module DeclaredActionTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"decl.switch.setting", {
            "Let other programs ask {0} to work with my files, screen, clipboard or the network",
            "Разрешить другим программам просить {0} работать с моими файлами, экраном, буфером обмена или сетью",
            "Дозволити іншим програмам просити {0} працювати з моїми файлами, екраном, буфером обміну або мережею",
            "Anderen Programmen erlauben, {0} um Arbeit mit meinen Dateien, dem Bildschirm, der Zwischenablage oder dem Netzwerk zu bitten",
            "Autoriser d'autres programmes à demander à {0} d'utiliser mes fichiers, l'écran, le presse-papiers ou le réseau"}},
        {"decl.switch.refusal", {
            "{0} does not let other programs run this action yet - turn on ""{1}"" in {0} Settings.",
            "{0} пока не разрешает другим программам запускать это действие - включите ""{1}"" в настройках {0}.",
            "{0} поки не дозволяє іншим програмам запускати цю дію - увімкніть ""{1}"" у налаштуваннях {0}.",
            "{0} erlaubt anderen Programmen diese Aktion noch nicht - schalten Sie ""{1}"" in den Einstellungen von {0} ein.",
            "{0} n'autorise pas encore d'autres programmes à lancer cette action - activez ""{1}"" dans les paramètres de {0}."}},
        {"decl.switch.refusalWithAction", {
            "{0} does not let other programs run ""{1}"" yet - turn on ""{2}"" in {0} Settings.",
            "{0} пока не разрешает другим программам запускать ""{1}"" - включите ""{2}"" в настройках {0}.",
            "{0} поки не дозволяє іншим програмам запускати ""{1}"" - увімкніть ""{2}"" у налаштуваннях {0}.",
            "{0} erlaubt anderen Programmen ""{1}"" noch nicht - schalten Sie ""{2}"" in den Einstellungen von {0} ein.",
            "{0} n'autorise pas encore d'autres programmes à lancer ""{1}"" - activez ""{2}"" dans les paramètres de {0}."}},
        {"decl.switch.programFallback", {"this program", "эта программа", "ця програма", "dieses Programm", "ce programme"}},
        {"decl.confirm.standard.one", {
            "Run ""{0}"" in {1} on ""{2}""? {3}",
            "Выполнить ""{0}"" в {1} для ""{2}""? {3}",
            "Виконати ""{0}"" у {1} для ""{2}""? {3}",
            """{0}"" in {1} für ""{2}"" ausführen? {3}",
            "Exécuter ""{0}"" dans {1} sur ""{2}"" ? {3}"}},
        {"decl.confirm.standard.many", {
            "Run ""{0}"" in {1} on {2} selected items? {3}",
            "Выполнить ""{0}"" в {1} для выбранных элементов ({2})? {3}",
            "Виконати ""{0}"" у {1} для вибраних елементів ({2})? {3}",
            """{0}"" in {1} für {2} ausgewählte Elemente ausführen? {3}",
            "Exécuter ""{0}"" dans {1} sur {2} éléments sélectionnés ? {3}"}},
        {"decl.confirm.strong.one", {
            "Confirm ""{0}"" in {1} on ""{2}"". {3}",
            "Подтвердите ""{0}"" в {1} для ""{2}"". {3}",
            "Підтвердьте ""{0}"" у {1} для ""{2}"". {3}",
            "Bestätigen Sie ""{0}"" in {1} für ""{2}"". {3}",
            "Confirmez ""{0}"" dans {1} sur ""{2}"". {3}"}},
        {"decl.confirm.strong.many", {
            "Confirm ""{0}"" in {1} on {2} selected items. {3}",
            "Подтвердите ""{0}"" в {1} для выбранных элементов ({2}). {3}",
            "Підтвердьте ""{0}"" у {1} для вибраних елементів ({2}). {3}",
            "Bestätigen Sie ""{0}"" in {1} für {2} ausgewählte Elemente. {3}",
            "Confirmez ""{0}"" dans {1} sur {2} éléments sélectionnés. {3}"}},
        {"decl.effect.changesInPlace", {
            "The selected files will be changed in place.",
            "Выбранные файлы будут изменены на месте.",
            "Вибрані файли буде змінено на місці.",
            "Die ausgewählten Dateien werden direkt geändert.",
            "Les fichiers sélectionnés seront modifiés sur place."}},
        {"decl.effect.moves", {
            "The selected files will be moved.",
            "Выбранные файлы будут перемещены.",
            "Вибрані файли буде переміщено.",
            "Die ausgewählten Dateien werden verschoben.",
            "Les fichiers sélectionnés seront déplacés."}},
        {"decl.effect.writes", {
            "This action changes files on your computer.",
            "Это действие изменяет файлы на компьютере.",
            "Ця дія змінює файли на комп'ютері.",
            "Diese Aktion ändert Dateien auf Ihrem Computer.",
            "Cette action modifie des fichiers sur votre ordinateur."}},
        {"decl.effect.deletes", {
            "This action deletes files and may not be reversible.",
            "Это действие удаляет файлы и может быть необратимым.",
            "Ця дія видаляє файли й може бути незворотною.",
            "Diese Aktion löscht Dateien und lässt sich möglicherweise nicht rückgängig machen.",
            "Cette action supprime des fichiers et peut être irréversible."}},
        {"decl.effect.sends", {
            "This action sends data off your computer.",
            "Это действие отправляет данные с вашего компьютера.",
            "Ця дія надсилає дані з вашого комп'ютера.",
            "Diese Aktion sendet Daten von Ihrem Computer weg.",
            "Cette action envoie des données hors de votre ordinateur."}},
        {"decl.confirm.btn.run", {"Run", "Выполнить", "Виконати", "Ausführen", "Exécuter"}},
        {"decl.confirm.btn.delete", {"Delete", "Удалить", "Видалити", "Löschen", "Supprimer"}},
        {"decl.confirm.btn.send", {"Send", "Отправить", "Надіслати", "Senden", "Envoyer"}},
        {"decl.confirm.btn.continue", {"Continue", "Продолжить", "Продовжити", "Fortfahren", "Continuer"}},
        {"decl.err.noItems", {
            "Select at least one file or folder first.",
            "Сначала выберите хотя бы один файл или папку.",
            "Спочатку виберіть принаймні один файл або теку.",
            "Wählen Sie zuerst mindestens eine Datei oder einen Ordner aus.",
            "Sélectionnez d'abord au moins un fichier ou un dossier."}},
        {"decl.err.secretArg", {
            "This action cannot be started because a secret cannot be passed on the command line.",
            "Это действие нельзя запустить: секреты нельзя передавать в командной строке.",
            "Цю дію не можна запустити: секрети не можна передавати в командному рядку.",
            "Diese Aktion kann nicht gestartet werden, da ein Geheimnis nicht über die Befehlszeile übergeben werden darf.",
            "Impossible de lancer cette action : un secret ne peut pas être transmis sur la ligne de commande."}},
        {"decl.err.listFile", {
            "Could not create the temporary file list for this action.",
            "Не удалось создать временный список файлов для этого действия.",
            "Не вдалося створити тимчасовий список файлів для цієї дії.",
            "Die temporäre Dateiliste für diese Aktion konnte nicht erstellt werden.",
            "Impossible de créer la liste temporaire de fichiers pour cette action."}},
        {"decl.err.invalidAction", {
            "This declared action is incomplete and cannot be run.",
            "Описание этого действия неполное, его нельзя запустить.",
            "Опис цієї дії неповний, її не можна запустити.",
            "Diese deklarierte Aktion ist unvollständig und kann nicht ausgeführt werden.",
            "Cette action déclarée est incomplète et ne peut pas être exécutée."}},
        {"decl.err.notQueueable", {
            "This action cannot run in the background or in a queue - run it directly instead.",
            "Это действие нельзя запустить в фоне или в очереди - запустите его напрямую.",
            "Цю дію не можна запустити у фоні або в черзі - запустіть її напряму.",
            "Diese Aktion kann nicht im Hintergrund oder in einer Warteschlange laufen - führen Sie sie direkt aus.",
            "Cette action ne peut pas s'exécuter en arrière-plan ou dans une file - lancez-la directement."}}
    }

    Private ReadOnly MeaningCaptions As New Dictionary(Of String, String())(StringComparer.OrdinalIgnoreCase) From {
        {"action.convert", {"Convert", "Конвертировать", "Конвертувати", "Konvertieren", "Convertir"}},
        {"action.convert-to-video", {"Convert to video", "Преобразовать в видео", "Перетворити на відео", "In Video umwandeln", "Convertir en vidéo"}},
        {"action.convert-layout", {"Convert layout", "Сменить раскладку текста", "Змінити розкладку тексту", "Layout umwandeln", "Convertir la disposition"}},
        {"action.copy", {"Copy", "Копировать", "Копіювати", "Kopieren", "Copier"}},
        {"action.move", {"Move", "Переместить", "Перемістити", "Verschieben", "Déplacer"}},
        {"action.delete", {"Delete", "Удалить", "Видалити", "Löschen", "Supprimer"}},
        {"action.edit", {"Edit", "Редактировать", "Редагувати", "Bearbeiten", "Modifier"}},
        {"action.archive", {"Archive", "Архивировать", "Архівувати", "Archiv", "Archive"}},
        {"action.unarchive", {"Restore from an archive", "Вернуть из архива", "Повернути з архіву", "Aus Archiv wiederherstellen", "Restaurer depuis une archive"}},
        {"action.share", {"Share", "Поделиться", "Поділитися", "Teilen", "Partager"}},
        {"action.send-to", {"Send to..", "Отправить в..", "Надіслати до..", "Senden an..", "Envoyer vers.."}},
        {"action.export", {"Export", "Экспорт", "Експорт", "Exportieren", "Exporter"}},
        {"action.import", {"Import", "Импорт", "Імпорт", "Importieren", "Importer"}},
        {"action.verify", {"Check", "Проверить", "Перевірити", "Prüfen", "Contrôler"}},
        {"action.compare", {"Compare", "Сравнить", "Порівняти", "Vergleichen", "Comparer"}},
        {"action.find-duplicates", {"Duplicate files", "Дубликаты файлов", "Дублікати файлів", "Doppelte Dateien", "Fichiers en double"}},
        {"action.wipe", {"Wipe", "Затереть", "Затерти", "Überschreiben", "Effacer"}},
        {"action.secure", {"Secure", "Сделать секретным", "Зробити секретним", "Geheim machen", "Rendre secret"}},
        {"action.unsecure", {"Unsecure", "Вернуть оригинал", "Повернути оригінал", "Original zurückholen", "Récupérer l'original"}},
        {"action.save", {"Save", "Сохранить", "Зберегти", "Speichern", "Sauvegarder"}},
        {"action.sync", {"Sync", "Синхронизировать", "Синхронізувати", "Synchronisieren", "Synchro"}},
        {"action.search", {"Search", "Поиск", "Пошук", "Suchen", "Recherche"}},
        {"action.scan", {"Scan", "Сканировать", "Сканувати", "Scannen", "Analyser"}},
        {"action.run", {"Run", "Запустить", "Запустити", "Starten", "Lancer"}},
        {"action.print", {"Print", "Печать", "Друк", "Drucken", "Imprimer"}},
        {"action.install", {"Install", "Установить", "Встановити", "Installieren", "Installer"}},
        {"action.image-to-file", {"Save image", "Сохранить изображение", "Зберегти зображення", "Bild speichern", "Enregistrer l'image"}},
        {"media.play", {"Play", "Воспроизвести", "Відтворити", "Spielen", "Jouer"}},
        {"media.record", {"Record", "Записать", "Записати", "Aufnehmen", "Enregistrer"}},
        {"media.slideshow", {"Slideshow", "Слайд-шоу", "Слайдшоу", "Diashow", "Diaporama"}},
        {"nav.open-external", {"Open in new window", "Открыть в новом окне", "Відкрити в новому вікні", "In neuem Fenster öffnen", "Ouvrir dans une nouvelle fenêtre"}},
        {"app.info", {"Information", "Информация", "Інформація", "Information", "Information"}},
        {"view.table", {"Table", "Таблица", "Таблиця", "Tabelle", "Tableau"}}
    }

    Public Function MeaningCaption(meaning As String, lang As String) As String
        If String.IsNullOrWhiteSpace(meaning) Then Return ""
        Dim row As String() = Nothing
        If Not MeaningCaptions.TryGetValue(meaning.Trim(), row) Then Return ""
        Dim idx = Array.IndexOf(Order, If(lang, "").Trim().ToLowerInvariant())
        Return row(Math.Max(0, idx))
    End Function

    Friend Function Lookup(key As String, lang As String, ByRef value As String) As Boolean
        Dim row As String() = Nothing
        If key Is Nothing OrElse Not Texts.TryGetValue(key, row) Then Return False
        value = row(Math.Max(0, Array.IndexOf(Order, lang)))
        Return True
    End Function

    Friend Function Missing() As List(Of String)
        Dim list = Texts.Where(Function(p) p.Value.Length <> Order.Length OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) p.Key).ToList()
        list.AddRange(MeaningCaptions.Where(Function(p) p.Value.Length <> Order.Length OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) "meaning:" & p.Key))
        Return list
    End Function

    Friend Function Has(key As String) As Boolean
        Return Texts.ContainsKey(key)
    End Function

End Module
