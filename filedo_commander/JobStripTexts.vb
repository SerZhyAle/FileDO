Option Strict On
Option Explicit On
Option Infer On

' The words of the jobs strip, the job details and the queue window (FILEDO-0418) in FileDO's five languages:
' en, ru, uk, de, fr. CommanderText.T reads them after the run texts. House style: plain "-" and "..".
Public Module JobStripTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"strip.name", {"Jobs", "Задания", "Завдання", "Aufträge", "Tâches"}},
        {"strip.state.running", {"running", "идёт", "триває", "läuft", "en cours"}},
        {"strip.phase.receiving", {"receiving", "приём", "отримання", "Empfang", "réception"}},
        {"strip.phase.sending", {"sending", "отправка", "надсилання", "Senden", "envoi"}},
        {"strip.state.waiting", {"waiting", "ждёт", "чекає", "wartet", "en attente"}},
        {"strip.state.done", {"done", "готово", "готово", "fertig", "terminé"}},
        {"strip.state.problems", {"done with problems", "готово с проблемами", "готово з проблемами", "fertig mit Problemen", "terminé avec des problèmes"}},
        {"strip.state.stopped", {"stopped", "остановлено", "зупинено", "angehalten", "arrêté"}},
        {"strip.state.interrupted", {"interrupted", "прервано", "перервано", "unterbrochen", "interrompu"}},
        {"strip.items.one", {"{0:N0} item", "{0:N0} объект", "{0:N0} об'єкт", "{0:N0} Element", "{0:N0} élément"}},
        {"strip.items.few", {"{0:N0} items", "{0:N0} объекта", "{0:N0} об'єкти", "{0:N0} Elemente", "{0:N0} éléments"}},
        {"strip.items.many", {"{0:N0} items", "{0:N0} объектов", "{0:N0} об'єктів", "{0:N0} Elemente", "{0:N0} éléments"}},
        {"strip.left", {"{0} left", "осталось {0}", "лишилося {0}", "noch {0}", "reste {0}"}},
        {"strip.since", {"{0} since start", "{0} с начала", "{0} від початку", "{0} seit Start", "{0} depuis le début"}},
        {"strip.inQueue", {"in queue {0}", "в очереди {0}", "у черзі {0}", "in Warteschlange {0}", "dans la file {0}"}},
        {"strip.forDisk", {"until its disk or share is back", "пока не вернётся его диск или общая папка", "доки не повернеться його диск або спільна папка",
                           "bis sein Laufwerk oder seine Freigabe zurück ist", "jusqu'au retour de son disque ou de son partage"}},
        {"strip.onLine", {"after the jobs of its disk", "после заданий своего диска", "після завдань свого диска", "nach den Aufträgen seines Laufwerks",
                          "après les tâches de son disque"}},
        {"strip.more", {"+{0} more - Jobs and queues..", "ещё {0} - Задания и очереди..", "ще {0} - Завдання та черги..",
                        "{0} weitere - Aufträge und Warteschlangen..", "{0} de plus - Tâches et files.."}},
        {"strip.clearDone", {"Clear done", "Очистить готовые", "Очистити готові", "Fertige leeren", "Effacer terminées"}},
        {"strip.menu.stop", {"_Stop", "_Остановить", "_Зупинити", "_Anhalten", "_Arrêter"}},
        {"strip.menu.continue", {"_Continue later", "_Продолжить позже", "_Продовжити пізніше", "Später _fortsetzen", "_Reprendre plus tard"}},
        {"strip.menu.startNow", {"Start _now", "_Начать сейчас", "_Почати зараз", "_Jetzt starten", "Démarrer _maintenant"}},
        {"strip.menu.move", {"_Move to another queue..", "_Переместить в другую очередь..", "_Перемістити в іншу чергу..",
                             "In andere Warteschlange _verschieben..", "_Déplacer dans une autre file.."}},
        {"strip.menu.problems", {"Show _problems..", "Показать _проблемы..", "Показати _проблеми..", "_Probleme zeigen..", "Afficher les _problèmes.."}},
        {"strip.menu.details", {"_Details..", "_Подробности..", "_Подробиці..", "_Details..", "_Détails.."}},
        {"strip.menu.destination", {"Open the _destination", "Открыть _место назначения", "Відкрити _місце призначення", "_Ziel öffnen",
                                    "Ouvrir la _destination"}},
        {"strip.menu.remove", {"_Remove from the list", "_Убрать из списка", "_Прибрати зі списку", "Aus der Liste _entfernen", "_Retirer de la liste"}},
        {"strip.menu.height", {"Strip _height", "_Высота строки", "_Висота рядка", "Leisten_höhe", "_Hauteur de la barre"}},
        {"strip.menu.queues", {"Jobs and _queues..", "Задания и _очереди..", "Завдання та _черги..", "Aufträge und _Warteschlangen..", "Tâches et _files.."}},
        {"strip.continued", {"Continued as run {0}", "Продолжено как запуск {0}", "Продовжено як запуск {0}", "Fortgesetzt als Lauf {0}",
                             "Reprise comme exécution {0}"}},
        {"strip.hostSaid", {"FileDO did not do it: {0}", "FileDO этого не сделал: {0}", "FileDO цього не зробив: {0}", "FileDO hat es nicht getan: {0}",
                            "FileDO ne l'a pas fait : {0}"}},
        {"strip.menu.progress", {"Copy pro_gress..", "_Ход копирования..", "_Хід копіювання..", "_Kopierfortschritt..", "Pro_gression de la copie.."}},
        {"details.showProgress", {"Pro_gress..", "Х_од..", "Х_ід..", "_Fortschritt..", "Pro_gression.."}},
        {"jobprog.title", {"Copy progress", "Ход копирования", "Хід копіювання", "Kopierfortschritt", "Progression de la copie"}},
        {"jobprog.total", {"Total progress", "Общий ход", "Загальний хід", "Gesamtfortschritt", "Progression totale"}},
        {"jobprog.files", {"Files: {0:N0} of {1:N0}", "Файлов: {0:N0} из {1:N0}", "Файлів: {0:N0} з {1:N0}", "Dateien: {0:N0} von {1:N0}", "Fichiers : {0:N0} sur {1:N0}"}},
        {"jobprog.files.list", {"Files", "Файлы", "Файли", "Dateien", "Fichiers"}},
        {"jobprog.noFiles", {"This job does not report progress for single files.", "Это задание не сообщает ход по отдельным файлам.", "Це завдання не повідомляє хід по окремих файлах.", "Dieser Auftrag meldet keinen Fortschritt für einzelne Dateien.", "Cette tâche ne signale pas la progression de chaque fichier."}},
        {"jobprog.notListed", {"Not listed: {0:N0}", "Не показано: {0:N0}", "Не показано: {0:N0}", "Nicht aufgeführt: {0:N0}", "Non affichés : {0:N0}"}},
        {"jobprog.state.copying", {"copying", "копируется", "копіюється", "wird kopiert", "en cours"}},
        {"jobprog.state.receiving", {"receiving", "приём", "отримання", "Empfang", "réception"}},
        {"jobprog.state.sending", {"sending", "отправка", "надсилання", "Senden", "envoi"}},
        {"jobprog.state.done", {"done", "готово", "готово", "fertig", "terminé"}},
        {"jobprog.state.failed", {"failed", "ошибка", "помилка", "fehlgeschlagen", "échec"}},
        {"jobprog.state.skipped", {"skipped", "пропущен", "пропущено", "übersprungen", "ignoré"}},
        {"details.title", {"Job details", "Подробности задания", "Подробиці завдання", "Auftragsdetails", "Détails de la tâche"}},
        {"details.command", {"Command", "Команда", "Команда", "Befehl", "Commande"}},
        {"details.state", {"State", "Состояние", "Стан", "Zustand", "État"}},
        {"details.place", {"Where it runs", "Где выполняется", "Де виконується", "Wo er läuft", "Où elle s'exécute"}},
        {"details.place.now", {"now", "сейчас", "зараз", "jetzt", "maintenant"}},
        {"details.origin", {"Who ran it", "Кто запустил", "Хто запустив", "Wer ihn startete", "Qui l'a lancée"}},
        {"origin.owner", {"you", "вы", "ви", "Sie", "vous"}},
        {"origin.schedule", {"a schedule", "расписание", "розклад", "ein Zeitplan", "une planification"}},
        {"origin.agent", {"an agent", "агент", "агент", "ein Agent", "un agent"}},
        {"origin.script", {"a script", "скрипт", "скрипт", "ein Skript", "un script"}},
        {"details.started", {"Started", "Начато", "Почато", "Gestartet", "Démarrée"}},
        {"details.ended", {"Ended", "Закончено", "Закінчено", "Beendet", "Terminée"}},
        {"details.progress", {"Progress", "Ход", "Хід", "Fortschritt", "Progression"}},
        {"details.result", {"Result", "Итог", "Підсумок", "Ergebnis", "Résultat"}},
        {"details.exitCode", {"exit {0}", "код {0}", "код {0}", "Code {0}", "code {0}"}},
        {"details.reason.interrupted", {"interrupted", "прервано", "перервано", "unterbrochen", "interrompue"}},
        {"details.reason.no-result", {"no result", "нет результата", "немає результату", "kein Ergebnis", "aucun résultat"}},
        {"details.reason.waiting-for-disk", {"waiting for disk", "ожидание диска", "очікування диска", "wartet auf Datenträger", "en attente du disque"}},
        {"details.reason.not-running", {"not running", "не запущено", "не запущено", "läuft nicht", "n'est pas en cours"}},
        {"details.reason.unreadable", {"unreadable", "нечитаемо", "нечитабельно", "unlesbar", "illisible"}},
        {"details.reason.no-answer", {"no answer", "нет ответа", "немає відповіді", "keine Antwort", "aucune réponse"}},
        {"details.reason.stored", {"stored", "сохранено", "збережено", "gespeichert", "stocké"}},
        {"details.reason.delivered", {"delivered", "доставлено", "доставлено", "zugestellt", "livré"}},
        {"details.reason.unknown-run", {"unknown run", "неизвестный запуск", "невідомий запуск", "unbekannter Lauf", "exécution inconnue"}},
        {"details.run", {"Run", "Запуск", "Запуск", "Lauf", "Exécution"}},
        {"details.events", {"Events file", "Файл событий", "Файл подій", "Ereignisdatei", "Fichier d'événements"}},
        {"details.problems", {"Problems", "Проблемы", "Проблеми", "Probleme", "Problèmes"}},
        {"details.noProblems", {"None", "Нет", "Немає", "Keine", "Aucun"}},
        {"queues.title", {"Jobs and queues", "Задания и очереди", "Завдання та черги", "Aufträge und Warteschlangen", "Tâches et files d'attente"}},
        {"queues.lines", {"Lines of the disks and jobs that run now", "Линии дисков и задания, идущие сейчас", "Лінії дисків і завдання, що виконуються зараз",
                          "Linien der Laufwerke und laufende Aufträge", "Lignes des disques et tâches en cours"}},
        {"queues.queue", {"Queue {0}", "Очередь {0}", "Черга {0}", "Warteschlange {0}", "File {0}"}},
        {"queues.queueHeld", {"Queue {0} (held)", "Очередь {0} (придержана)", "Черга {0} (притримана)", "Warteschlange {0} (angehalten)", "File {0} (suspendue)"}},
        {"queues.empty", {"No jobs", "Нет заданий", "Немає завдань", "Keine Aufträge", "Aucune tâche"}},
        {"queues.hold", {"_Hold", "_Придержать", "_Притримати", "_Anhalten", "_Suspendre"}},
        {"queues.start", {"_Start", "_Запустить", "_Запустити", "_Starten", "_Démarrer"}}
    }

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If Not Texts.TryGetValue(key, values) Then Return False
        Dim index = Array.IndexOf(Order, lang)
        text = values(If(index < 0 OrElse index >= values.Length, 0, index))
        Return True
    End Function

    Friend Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        If Not Order.SequenceEqual(SharedPrefs.Languages) Then result.Add("strip texts: language order differs from SharedPrefs.Languages")
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
            For i = 0 To Math.Min(pair.Value.Length, Order.Length) - 1
                If String.IsNullOrWhiteSpace(pair.Value(i)) Then result.Add(Order(i) & ": " & pair.Key)
            Next
        Next
        Return result
    End Function
End Module
