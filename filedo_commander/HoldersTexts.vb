Option Strict On
Option Explicit On
Option Infer On

' The texts of "Who uses this file?" and "Unblock downloaded files" (FILEDO-1074).
Public Module HoldersTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"hold.checking", {"Checking..", "Проверка..", "Перевірка..", "Wird geprüft..", "Vérification.."}},
        {"hold.found", {"Programs holding it: {0}", "Программы, которые его держат: {0}", "Програми, що його тримають: {0}", "Programme, die es verwenden: {0}", "Programmes qui l'utilisent : {0}"}},
        {"hold.nothing", {"Nothing holds it right now.", "Сейчас его никто не держит.", "Зараз його ніхто не тримає.", "Zurzeit verwendet es niemand.", "Rien ne l'utilise en ce moment."}},
        {"hold.unverified", {"Could not verify: Windows did not answer for everything.", "Проверить не удалось: Windows ответила не обо всём.", "Перевірити не вдалося: Windows відповіла не про все.", "Nicht prüfbar: Windows hat nicht für alles geantwortet.", "Vérification impossible : Windows n'a pas répondu pour tout."}},
        {"hold.partial", {"The list may be incomplete: Windows did not answer for everything.", "Список может быть неполным: Windows ответила не обо всём.", "Список може бути неповним: Windows відповіла не про все.", "Die Liste ist eventuell unvollständig.", "La liste est peut-être incomplète."}},
        {"hold.folder", {"A program whose current folder is here is not reported.", "Программа, для которой эта папка текущая, в список не попадает.", "Програма, для якої ця папка поточна, до списку не потрапляє.", "Ein Programm mit diesem Ordner als Arbeitsordner wird nicht gemeldet.", "Un programme dont c'est le dossier courant n'est pas signalé."}},
        {"hold.row", {"{0} (process {1})", "{0} (процесс {1})", "{0} (процес {1})", "{0} (Prozess {1})", "{0} (processus {1})"}},
        {"hold.refresh", {"Refresh", "Обновить", "Оновити", "Aktualisieren", "Actualiser"}},
        {"hold.copy", {"Copy the list", "Копировать список", "Копіювати список", "Liste kopieren", "Copier la liste"}},
        {"hold.button", {"Who uses this file?", "Кто использует файл?", "Хто використовує файл?", "Wer verwendet die Datei?", "Qui utilise ce fichier ?"}},
        {"unb.scan", {"Looking for download marks: {0}", "Поиск меток загрузки: {0}", "Пошук позначок завантаження: {0}", "Download-Markierungen suchen: {0}", "Recherche des marques de téléchargement : {0}"}},
        {"unb.run", {"Unblock downloaded files: {0}", "Разблокировка скачанных файлов: {0}", "Розблокування завантажених файлів: {0}", "Heruntergeladene Dateien freigeben: {0}", "Débloquer les fichiers téléchargés : {0}"}},
        {"unb.ask", {"Files marked as downloaded from the internet: {0}. Windows will no longer warn about them after unblocking.", "Файлов с меткой «скачано из интернета»: {0}. После разблокировки Windows перестанет о них предупреждать.", "Файлів із позначкою «завантажено з інтернету»: {0}. Після розблокування Windows перестане про них попереджати.", "Als aus dem Internet heruntergeladen markierte Dateien: {0}. Danach warnt Windows nicht mehr davor.", "Fichiers marqués comme téléchargés d'Internet : {0}. Windows ne les signalera plus après le déblocage."}},
        {"unb.more", {"..and {0} more", "..и ещё {0}", "..і ще {0}", "..und {0} weitere", "..et {0} de plus"}},
        {"unb.yes", {"Unblock", "Разблокировать", "Розблокувати", "Freigeben", "Débloquer"}},
        {"unb.none", {"Nothing to unblock: no file has the download mark.", "Разблокировать нечего: меток загрузки нет.", "Розблоковувати нічого: позначок завантаження немає.", "Nichts freizugeben: keine Datei ist markiert.", "Rien à débloquer : aucun fichier n'est marqué."}},
        {"unb.done", {"Unblocked: {0}. Skipped: {1}.", "Разблокировано: {0}. Пропущено: {1}.", "Розблоковано: {0}. Пропущено: {1}.", "Freigegeben: {0}. Übersprungen: {1}.", "Débloqués : {0}. Ignorés : {1}."}},
        {"unb.failed", {"Unblock did not finish: {0}", "Разблокировка не завершена: {0}", "Розблокування не завершено: {0}", "Freigabe nicht abgeschlossen: {0}", "Déblocage non terminé : {0}"}}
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
