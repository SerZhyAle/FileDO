Option Strict On
Option Explicit On
Option Infer On

' The words of the folder comparison window (FILEDO-0911) in FileDO's five languages: en, ru, uk, de, fr.
Public Module SyncTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"sync.title", {"Compare folders", "Сравнение папок", "Порівняння тек", "Ordner vergleichen", "Comparer les dossiers"}},
        {"sync.left", {"Left: {0}", "Слева: {0}", "Зліва: {0}", "Links: {0}", "Gauche : {0}"}},
        {"sync.right", {"Right: {0}", "Справа: {0}", "Праворуч: {0}", "Rechts: {0}", "Droite : {0}"}},
        {"sync.quick", {"Quick: size and date only", "Быстро: только размер и дата", "Швидко: лише розмір і дата", "Schnell: nur Größe und Datum", "Rapide : taille et date seulement"}},
        {"sync.recurse", {"Include subfolders", "С подпапками", "З підтеками", "Unterordner einbeziehen", "Inclure les sous-dossiers"}},
        {"sync.compare", {"Compare", "Сравнить", "Порівняти", "Vergleichen", "Comparer"}},
        {"sync.run", {"Synchronize", "Синхронизировать", "Синхронізувати", "Synchronisieren", "Synchroniser"}},
        {"sync.job", {"Synchronize {0} and {1}", "Синхронизация {0} и {1}", "Синхронізація {0} і {1}", "{0} und {1} synchronisieren", "Synchroniser {0} et {1}"}},
        {"sync.sent", {"Handed to FileDO as one job. Its progress is in the main window.", "Передано в FileDO одним заданием. Ход виден в главном окне.", "Передано у FileDO одним завданням. Перебіг видно в головному вікні.", "Als ein Auftrag an FileDO übergeben. Der Fortschritt steht im Hauptfenster.", "Transmis à FileDO comme une seule tâche. La progression est dans la fenêtre principale."}},
        {"sync.done", {"Synchronized. One undo (Ctrl+Z in the main window) takes both sides back.", "Синхронизировано. Одна отмена (Ctrl+Z в главном окне) вернёт обе стороны.", "Синхронізовано. Одне скасування (Ctrl+Z у головному вікні) поверне обидві сторони.", "Synchronisiert. Ein Rückgängig (Strg+Z im Hauptfenster) stellt beide Seiten wieder her.", "Synchronisé. Une seule annulation (Ctrl+Z dans la fenêtre principale) rétablit les deux côtés."}},
        {"sync.stale", {"The folders changed after the comparison, so nothing was synchronized. Press Compare again.", "Папки изменились после сравнения, поэтому ничего не синхронизировано. Нажмите «Сравнить» ещё раз.", "Теки змінилися після порівняння, тому нічого не синхронізовано. Натисніть «Порівняти» ще раз.", "Die Ordner haben sich nach dem Vergleich geändert, deshalb wurde nichts synchronisiert. Erneut auf Vergleichen klicken.", "Les dossiers ont changé après la comparaison, rien n'a donc été synchronisé. Cliquez de nouveau sur Comparer."}},
        {"sync.jobFailed", {"Synchronization did not finish. See the job in the main window, then compare again.", "Синхронизация не завершилась. Посмотрите задание в главном окне и сравните ещё раз.", "Синхронізація не завершилася. Перегляньте завдання в головному вікні та порівняйте ще раз.", "Die Synchronisierung wurde nicht abgeschlossen. Den Auftrag im Hauptfenster ansehen und erneut vergleichen.", "La synchronisation n'a pas abouti. Consultez la tâche dans la fenêtre principale, puis comparez de nouveau."}},
        {"sync.cancel", {"Stop", "Остановить", "Зупинити", "Anhalten", "Arrêter"}},
        {"sync.filter.all", {"All", "Все", "Усі", "Alle", "Tout"}},
        {"sync.filter.differences", {"Differences", "Различия", "Відмінності", "Unterschiede", "Différences"}},
        {"sync.filter.unresolved", {"Not chosen", "Не выбрано", "Не вибрано", "Nicht gewählt", "Non choisi"}},
        {"sync.filter.deletions", {"Deletions", "Удаления", "Видалення", "Löschungen", "Suppressions"}},
        {"sync.col.name", {"File", "Файл", "Файл", "Datei", "Fichier"}},
        {"sync.col.left", {"Left: bytes, date", "Слева: байты, дата", "Зліва: байти, дата", "Links: Bytes, Datum", "Gauche : octets, date"}},
        {"sync.col.direction", {"Direction (press to change)", "Действие (нажмите, чтобы сменить)", "Дія (натисніть, щоб змінити)", "Richtung (zum Ändern klicken)", "Sens (cliquer pour changer)"}},
        {"sync.col.right", {"Right: bytes, date", "Справа: байты, дата", "Праворуч: байти, дата", "Rechts: Bytes, Datum", "Droite : octets, date"}},
        {"sync.absent", {"-", "-", "-", "-", "-"}},
        {"sync.dir.copy-left", {"<- Copy to left", "<- Копировать влево", "<- Копіювати вліво", "<- Nach links kopieren", "<- Copier à gauche"}},
        {"sync.dir.copy-right", {"Copy to right ->", "Копировать вправо ->", "Копіювати вправо ->", "Nach rechts kopieren ->", "Copier à droite ->"}},
        {"sync.dir.delete-left", {"Delete on left", "Удалить слева", "Видалити зліва", "Links löschen", "Supprimer à gauche"}},
        {"sync.dir.delete-right", {"Delete on right", "Удалить справа", "Видалити праворуч", "Rechts löschen", "Supprimer à droite"}},
        {"sync.dir.equal", {"= Equal", "= Одинаковые", "= Однакові", "= Gleich", "= Identiques"}},
        {"sync.dir.unresolved", {"? Not chosen", "? Не выбрано", "? Не вибрано", "? Nicht gewählt", "? Non choisi"}},
        {"sync.result.same", {"same", "совпадает", "збігається", "gleich", "identique"}},
        {"sync.result.different", {"different", "отличается", "відрізняється", "verschieden", "différent"}},
        {"sync.result.onlyLeft", {"only on the left", "только слева", "лише зліва", "nur links", "à gauche seulement"}},
        {"sync.result.onlyRight", {"only on the right", "только справа", "лише праворуч", "nur rechts", "à droite seulement"}},
        {"sync.result.unreadable", {"could not be read", "не удалось прочитать", "не вдалося прочитати", "nicht lesbar", "illisible"}},
        {"sync.result.collision", {"names collide", "конфликт имён", "конфлікт імен", "Namenskonflikt", "conflit de noms"}},
        {"sync.counts", {"Copy to right: {0}, copy to left: {1}. Delete on left: {2}, delete on right: {3}. Not chosen: {4}.", "Копировать вправо: {0}, влево: {1}. Удалить слева: {2}, справа: {3}. Не выбрано: {4}.", "Копіювати вправо: {0}, вліво: {1}. Видалити зліва: {2}, праворуч: {3}. Не вибрано: {4}.", "Nach rechts kopieren: {0}, nach links: {1}. Links löschen: {2}, rechts löschen: {3}. Nicht gewählt: {4}.", "Copier à droite : {0}, à gauche : {1}. Supprimer à gauche : {2}, à droite : {3}. Non choisi : {4}."}},
        {"sync.previous", {"Previous page", "Предыдущая страница", "Попередня сторінка", "Vorherige Seite", "Page précédente"}},
        {"sync.next", {"Next page", "Следующая страница", "Наступна сторінка", "Nächste Seite", "Page suivante"}},
        {"sync.scanning", {"Comparing..", "Идёт сравнение..", "Триває порівняння..", "Vergleich läuft..", "Comparaison en cours.."}},
        {"sync.found", {"Files compared: {0}. Nothing has been changed.", "Сравнено файлов: {0}. Ничего не изменено.", "Порівняно файлів: {0}. Нічого не змінено.", "Verglichene Dateien: {0}. Nichts wurde geändert.", "Fichiers comparés : {0}. Rien n'a été modifié."}},
        {"sync.empty", {"There are no files to compare.", "Нет файлов для сравнения.", "Немає файлів для порівняння.", "Keine Dateien zu vergleichen.", "Aucun fichier à comparer."}},
        {"sync.cancelled", {"The comparison was stopped.", "Сравнение остановлено.", "Порівняння зупинено.", "Der Vergleich wurde angehalten.", "La comparaison a été arrêtée."}},
        {"sync.failed", {"The comparison did not work. Nothing has been changed.", "Сравнить не получилось. Ничего не изменено.", "Порівняти не вдалося. Нічого не змінено.", "Der Vergleich hat nicht geklappt. Nichts wurde geändert.", "La comparaison a échoué. Rien n'a été modifié."}},
        {"sync.noFileDo", {"filedo.exe was not found.", "filedo.exe не найден.", "filedo.exe не знайдено.", "filedo.exe wurde nicht gefunden.", "filedo.exe est introuvable."}},
        {"sync.badFolder", {"Both panels must show a folder on a disk.", "В обеих панелях должна быть открыта папка на диске.", "В обох панелях має бути відкрита тека на диску.", "Beide Fenster müssen einen Ordner auf einem Datenträger zeigen.", "Les deux panneaux doivent afficher un dossier sur un disque."}},
        {"sync.overlap", {"The two panels show the same folder, or one is inside the other.", "В панелях одна и та же папка, или одна внутри другой.", "У панелях та сама тека, або одна всередині іншої.", "Beide Fenster zeigen denselben Ordner, oder einer liegt im anderen.", "Les deux panneaux affichent le même dossier, ou l'un est dans l'autre."}}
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

    Friend Function Has(key As String) As Boolean
        Return Texts.ContainsKey(key)
    End Function

End Module
