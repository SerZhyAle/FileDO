Option Strict On
Option Explicit On
Option Infer On

' The words of the checksum workflows (FILEDO-1071) in FileDO's five languages: en, ru, uk, de, fr.
Public Module ChecksumTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"sum.algorithm", {"Algorithm", "Алгоритм", "Алгоритм", "Algorithmus", "Algorithme"}},
        {"sum.combined", {"One list for all items", "Один список на все объекты", "Один список на всі об'єкти", "Eine Liste für alle Elemente", "Une liste pour tous les éléments"}},
        {"sum.perItem", {"One file per item", "Отдельный файл на каждый объект", "Окремий файл на кожен об'єкт", "Eine Datei je Element", "Un fichier par élément"}},
        {"sum.beside", {"Save beside the selection", "Сохранить рядом с выбранным", "Зберегти поруч із вибраним", "Neben der Auswahl speichern", "Enregistrer à côté de la sélection"}},
        {"sum.other", {"Save in the other panel", "Сохранить в другой панели", "Зберегти в іншій панелі", "Im anderen Fenster speichern", "Enregistrer dans l'autre panneau"}},
        {"sum.create", {"Create", "Создать", "Створити", "Erstellen", "Créer"}},
        {"sum.close", {"Close", "Закрыть", "Закрити", "Schließen", "Fermer"}},
        {"sum.exists", {"Already there, nothing was written: {0}", "Уже есть, ничего не записано: {0}", "Уже є, нічого не записано: {0}", "Bereits vorhanden, nichts geschrieben: {0}", "Existe déjà, rien n'a été écrit : {0}"}},
        {"sum.sameName", {"Two items would get the same file name. Choose one list for all.", "Два объекта получили бы одно имя файла. Выберите один список на все.", "Два об'єкти отримали б одну назву файлу. Виберіть один список на всі.", "Zwei Elemente bekämen denselben Dateinamen. Wählen Sie eine Liste für alle.", "Deux éléments auraient le même nom de fichier. Choisissez une liste pour tous."}},
        {"sum.oneDrive", {"Select items on one drive.", "Выберите объекты на одном диске.", "Виберіть об'єкти на одному диску.", "Wählen Sie Elemente auf einem Laufwerk.", "Sélectionnez des éléments sur un seul lecteur."}},
        {"sum.noFileDo", {"filedo.exe was not found.", "filedo.exe не найден.", "filedo.exe не знайдено.", "filedo.exe wurde nicht gefunden.", "filedo.exe est introuvable."}},
        {"sum.noClip", {"The clipboard holds no checksum.", "В буфере обмена нет контрольной суммы.", "У буфері обміну немає контрольної суми.", "Die Zwischenablage enthält keine Prüfsumme.", "Le presse-papiers ne contient aucune somme de contrôle."}},
        {"sum.run.verify", {"Verify checksums: {0}", "Проверка контрольных сумм: {0}", "Перевірка контрольних сум: {0}", "Prüfsummen prüfen: {0}", "Vérifier les sommes : {0}"}},
        {"sum.run.compare", {"Compare checksum: {0}", "Сравнение контрольной суммы: {0}", "Порівняння контрольної суми: {0}", "Prüfsumme vergleichen: {0}", "Comparer la somme : {0}"}},
        {"sum.notChecked", {"Nothing was checked", "Ничего не проверено", "Нічого не перевірено", "Nichts wurde geprüft", "Rien n'a été vérifié"}},
        {"sum.badLines", {"{0}: these lines cannot be read: {1}", "{0}: не читаются строки: {1}", "{0}: не читаються рядки: {1}", "{0}: diese Zeilen sind nicht lesbar: {1}", "{0} : lignes illisibles : {1}"}},
        {"sum.empty", {"{0} lists no files.", "В {0} не перечислено ни одного файла.", "У {0} не перелічено жодного файлу.", "{0} nennt keine Dateien.", "{0} ne liste aucun fichier."}},
        {"sum.failed", {"{0} could not be checked: {1}", "Не удалось проверить {0}: {1}", "Не вдалося перевірити {0}: {1}", "{0} konnte nicht geprüft werden: {1}", "Impossible de vérifier {0} : {1}"}},
        {"sum.passed", {"All listed files match", "Все файлы из списка совпадают", "Усі файли зі списку збігаються", "Alle aufgeführten Dateien stimmen überein", "Tous les fichiers listés concordent"}},
        {"sum.notPassed", {"The check did not pass", "Проверка не пройдена", "Перевірку не пройдено", "Die Prüfung ist nicht bestanden", "La vérification a échoué"}},
        {"sum.counts", {"OK: {0}, mismatched: {1}, missing: {2}, unreadable: {3}", "OK: {0}, не совпадают: {1}, отсутствуют: {2}, не читаются: {3}", "OK: {0}, не збігаються: {1}, відсутні: {2}, не читаються: {3}", "OK: {0}, abweichend: {1}, fehlend: {2}, nicht lesbar: {3}", "OK : {0}, différents : {1}, manquants : {2}, illisibles : {3}"}},
        {"sum.group.ok", {"OK", "OK", "OK", "OK", "OK"}},
        {"sum.group.differed", {"Mismatched", "Не совпадают", "Не збігаються", "Abweichend", "Différents"}},
        {"sum.group.missing", {"Missing", "Отсутствуют", "Відсутні", "Fehlend", "Manquants"}},
        {"sum.group.unreadable", {"Unreadable", "Не читаются", "Не читаються", "Nicht lesbar", "Illisibles"}},
        {"sum.jump", {"Jump to file", "Перейти к файлу", "Перейти до файлу", "Zur Datei springen", "Aller au fichier"}},
        {"sum.toList", {"Mismatched and missing to the Working list", "Несовпавшие и отсутствующие в рабочий список", "Незбіжні та відсутні до робочого списку", "Abweichende und fehlende in die Arbeitsliste", "Différents et manquants vers la liste de travail"}},
        {"sum.listName", {"Check of {0}", "Проверка {0}", "Перевірка {0}", "Prüfung von {0}", "Vérification de {0}"}},
        {"sum.match", {"Match", "Совпадает", "Збігається", "Stimmt überein", "Concordance"}},
        {"sum.mismatch", {"Mismatch", "Не совпадает", "Не збігається", "Stimmt nicht überein", "Différence"}},
        {"sum.expected", {"On the clipboard", "В буфере обмена", "У буфері обміну", "In der Zwischenablage", "Dans le presse-papiers"}},
        {"sum.actual", {"Of the file", "У файла", "У файлу", "Der Datei", "Du fichier"}}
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
