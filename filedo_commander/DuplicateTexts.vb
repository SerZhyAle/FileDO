Option Strict On
Option Explicit On
Option Infer On

' The words of the duplicate review window (FILEDO-0703) in FileDO's five languages: en, ru, uk, de, fr.
Public Module DuplicateTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"dups.title", {"Duplicate files", "Дубликаты файлов", "Дублікати файлів", "Doppelte Dateien", "Fichiers en double"}},
        {"dups.places", {"Folders to search, one per line", "Папки для поиска, по одной в строке", "Теки для пошуку, по одній у рядку", "Zu durchsuchende Ordner, je Zeile einer", "Dossiers à analyser, un par ligne"}},
        {"dups.scan", {"Search", "Искать", "Шукати", "Suchen", "Rechercher"}},
        {"dups.cancel", {"Stop", "Остановить", "Зупинити", "Anhalten", "Arrêter"}},
        {"dups.newest", {"Keep the newest", "Оставить новые", "Залишити новіші", "Neueste behalten", "Garder les plus récents"}},
        {"dups.oldest", {"Keep the oldest", "Оставить старые", "Залишити старіші", "Älteste behalten", "Garder les plus anciens"}},
        {"dups.fromFolder", {"Keep from this folder", "Оставить из этой папки", "Залишити з цієї теки", "Aus diesem Ordner behalten", "Garder depuis ce dossier"}},
        {"dups.apply", {"Send the other copies to the Recycle Bin", "Отправить остальные копии в Корзину", "Відправити решту копій до Кошика", "Übrige Kopien in den Papierkorb", "Envoyer les autres copies à la Corbeille"}},
        {"dups.group", {"Group {0} - copies: {1}, bytes each: {2}", "Группа {0} - копий: {1}, байт в каждой: {2}", "Група {0} - копій: {1}, байтів у кожній: {2}", "Gruppe {0} - Kopien: {1}, Bytes je Kopie: {2}", "Groupe {0} - copies : {1}, octets chacune : {2}"}},
        {"dups.scanning", {"Searching..", "Идёт поиск..", "Триває пошук..", "Suche läuft..", "Recherche en cours.."}},
        {"dups.cancelled", {"The search was stopped. Nothing was removed.", "Поиск остановлен. Ничего не удалено.", "Пошук зупинено. Нічого не видалено.", "Die Suche wurde angehalten. Nichts wurde entfernt.", "Recherche arrêtée. Rien n'a été supprimé."}},
        {"dups.failed", {"That did not work. Nothing was removed.", "Не получилось. Ничего не удалено.", "Не вдалося. Нічого не видалено.", "Das hat nicht geklappt. Nichts wurde entfernt.", "L'opération a échoué. Rien n'a été supprimé."}},
        {"dups.incomplete", {"The search is incomplete: items that could not be read: {0}. Removal is off.", "Поиск неполный: не удалось прочитать объектов: {0}. Удаление отключено.", "Пошук неповний: не вдалося прочитати об'єктів: {0}. Видалення вимкнено.", "Die Suche ist unvollständig: nicht lesbare Elemente: {0}. Entfernen ist aus.", "Recherche incomplète : éléments illisibles : {0}. La suppression est désactivée."}},
        {"dups.none", {"No duplicates found.", "Дубликаты не найдены.", "Дублікатів не знайдено.", "Keine Duplikate gefunden.", "Aucun doublon trouvé."}},
        {"dups.previous", {"Previous page", "Предыдущая страница", "Попередня сторінка", "Vorherige Seite", "Page précédente"}},
        {"dups.next", {"Next page", "Следующая страница", "Наступна сторінка", "Nächste Seite", "Page suivante"}},
        {"dups.found", {"Groups: {0}, extra copies: {1}. Choose the copy to keep in every group.", "Групп: {0}, лишних копий: {1}. Выберите в каждой группе копию, которую оставить.", "Груп: {0}, зайвих копій: {1}. Виберіть у кожній групі копію, яку залишити.", "Gruppen: {0}, überzählige Kopien: {1}. Wählen Sie je Gruppe die Kopie, die bleibt.", "Groupes : {0}, copies en trop : {1}. Choisissez la copie à garder dans chaque groupe."}},
        {"dups.stale", {"Files changed after the search. Nothing was removed - search again.", "Файлы изменились после поиска. Ничего не удалено - повторите поиск.", "Файли змінилися після пошуку. Нічого не видалено - повторіть пошук.", "Dateien wurden nach der Suche geändert. Nichts wurde entfernt - bitte neu suchen.", "Des fichiers ont changé après la recherche. Rien n'a été supprimé - relancez la recherche."}},
        {"dups.noFileDo", {"filedo.exe was not found.", "filedo.exe не найден.", "filedo.exe не знайдено.", "filedo.exe wurde nicht gefunden.", "filedo.exe est introuvable."}},
        {"dups.badFolder", {"Name existing folders, one per line.", "Укажите существующие папки, по одной в строке.", "Укажіть наявні теки, по одній у рядку.", "Vorhandene Ordner angeben, je Zeile einer.", "Indiquez des dossiers existants, un par ligne."}},
        {"dups.sent", {"Started as one job. Its result and Undo are on the jobs strip; if a file changed, it removes nothing - search again.", "Запущено одним заданием. Результат и отмена - в полосе заданий; если файл изменился, ничего не удаляется - повторите поиск.", "Запущено одним завданням. Результат і скасування - у смузі завдань; якщо файл змінився, нічого не видаляється - повторіть пошук.", "Als ein Auftrag gestartet. Ergebnis und Rückgängig stehen in der Auftragsleiste; wurde eine Datei geändert, wird nichts entfernt - neu suchen.", "Lancé en une seule tâche. Le résultat et l'annulation sont dans la barre des tâches ; si un fichier a changé, rien n'est supprimé - relancez la recherche."}}
    }

    Friend Function Lookup(key As String, lang As String, ByRef value As String) As Boolean
        Dim row As String() = Nothing
        If key Is Nothing OrElse Not Texts.TryGetValue(key, row) Then Return False
        value = row(Math.Max(0, Array.IndexOf(Order, lang)))
        Return True
    End Function

    Friend Function Missing() As List(Of String)
        Return Texts.Where(Function(p) p.Value.Length <> Order.Length OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) p.Key).ToList()
    End Function

End Module
