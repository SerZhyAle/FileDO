Option Strict On
Option Explicit On
Option Infer On

' The texts of the "Statistics and logs" window (FILEDO-1322, logs: FILEDO-1323). No WPF types: compiles
' with the model rows.
Public Module StatisticsTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"grp.history.statistics", {"Statistics and logs", "Статистика и журналы", "Статистика й журнали", "Statistik und Protokolle", "Statistiques et journaux"}},
        {"log.title", {"Logs", "Журналы", "Журнали", "Protokolle", "Journaux"}},
        {"log.keep", {"Keep a log", "Вести журнал", "Вести журнал", "Protokoll führen", "Tenir un journal"}},
        {"log.mode.full", {"Full", "Полный", "Повний", "Vollständig", "Complet"}},
        {"log.mode.basic", {"Main data only", "Только основные данные", "Лише основні дані", "Nur Hauptdaten", "Données principales seulement"}},
        {"log.mode.full.about", {"Writes the names of files and folders and the commands run; passwords are never written.",
                                 "Записывает имена файлов и папок и запущенные команды; пароли не записываются никогда.",
                                 "Записує імена файлів і тек та запущені команди; паролі не записуються ніколи.",
                                 "Schreibt Datei- und Ordnernamen sowie ausgeführte Befehle; Kennwörter werden nie geschrieben.",
                                 "Écrit les noms des fichiers et dossiers et les commandes lancées ; les mots de passe ne sont jamais écrits."}},
        {"log.mode.basic.about", {"Writes no names of files and folders: only times, actions, counts and results.",
                                  "Не записывает имена файлов и папок: только время, действия, количество и результаты.",
                                  "Не записує імена файлів і тек: лише час, дії, кількість і результати.",
                                  "Schreibt keine Datei- und Ordnernamen: nur Zeiten, Aktionen, Anzahlen und Ergebnisse.",
                                  "N'écrit aucun nom de fichier ni de dossier : seulement heures, actions, nombres et résultats."}},
        {"log.files", {"Log files", "Файлы журнала", "Файли журналу", "Protokolldateien", "Fichiers journaux"}},
        {"log.open", {"Open", "Открыть", "Відкрити", "Öffnen", "Ouvrir"}},
        {"log.clear", {"Clear..", "Очистить..", "Очистити..", "Leeren..", "Effacer.."}},
        {"log.clear.ask", {"Delete all log files and the crash record? This cannot be undone.",
                           "Удалить все файлы журнала и запись о сбоях? Отменить это нельзя.",
                           "Видалити всі файли журналу та запис про збої? Скасувати це не можна.",
                           "Alle Protokolldateien und das Absturzprotokoll löschen? Das lässt sich nicht rückgängig machen.",
                           "Supprimer tous les fichiers journaux et le rapport de plantage ? Action irréversible."}},
        {"log.clear.yes", {"Clear", "Очистить", "Очистити", "Leeren", "Effacer"}},
        {"log.trim.ask", {"Delete the logs before {0}? Files that will be deleted: {1}.",
                          "Удалить журналы раньше {0}? Будет удалено файлов: {1}.",
                          "Видалити журнали раніше {0}? Буде видалено файлів: {1}.",
                          "Protokolle vor {0} löschen? Gelöschte Dateien: {1}.",
                          "Supprimer les journaux antérieurs au {0} ? Fichiers supprimés : {1}."}},
        {"log.clean", {"Delete logs older than", "Удалять журналы старше", "Видаляти журнали, старші за", "Protokolle löschen, die älter sind als", "Supprimer les journaux de plus de"}},
        {"log.clean.days", {"days", "дней", "днів", "Tage", "jours"}},
        {"log.clean.when", {"Done when Commander starts and when the day changes.",
                            "Выполняется при запуске Commander и при смене дня.",
                            "Виконується під час запуску Commander і зі зміною дня.",
                            "Erfolgt beim Start von Commander und beim Tageswechsel.",
                            "Fait au démarrage de Commander et au changement de jour."}},
        {"log.empty.off", {"The log is off and there are no log files.",
                           "Журнал выключен, файлов журнала нет.",
                           "Журнал вимкнено, файлів журналу немає.",
                           "Das Protokoll ist aus und es gibt keine Protokolldateien.",
                           "Le journal est désactivé et il n'y a aucun fichier journal."}},
        {"log.empty.none", {"There are no log files yet.", "Файлов журнала пока нет.", "Файлів журналу поки немає.", "Noch gibt es keine Protokolldateien.", "Il n'y a pas encore de fichier journal."}},
        {"stat.collect",{"Collect statistics", "Собирать статистику", "Збирати статистику", "Statistik erfassen", "Collecter les statistiques"}},
        {"stat.mode.full", {"Full", "Полная", "Повна", "Vollständig", "Complètes"}},
        {"stat.mode.basic", {"Main figures only", "Только основные показатели", "Лише основні показники", "Nur Hauptwerte", "Chiffres principaux seulement"}},
        {"stat.view.main", {"Main", "Основная", "Основна", "Übersicht", "Principal"}},
        {"stat.view.detail", {"Detailed", "Детальная", "Детальна", "Details", "Détaillé"}},
        {"stat.privacy", {"The statistics stay on this computer, are sent nowhere and hold no names of files or folders.",
                          "Статистика остаётся на этом компьютере, никуда не отправляется и не содержит имён файлов и папок.",
                          "Статистика залишається на цьому комп'ютері, нікуди не надсилається й не містить імен файлів і тек.",
                          "Die Statistik bleibt auf diesem Computer, wird nirgendwohin gesendet und enthält keine Datei- oder Ordnernamen.",
                          "Les statistiques restent sur cet ordinateur, ne sont envoyées nulle part et ne contiennent aucun nom de fichier ou de dossier."}},
        {"stat.trim", {"Trim to date..", "Обрезать до даты..", "Обрізати до дати..", "Bis Datum kürzen..", "Couper avant une date.."}},
        {"stat.trim.pick", {"Remove everything before:", "Удалить всё раньше:", "Видалити все раніше:", "Alles entfernen vor:", "Supprimer tout ce qui précède :"}},
        {"stat.trim.ask", {"Remove everything before {0}? Days that will be deleted: {1}.",
                           "Удалить всё раньше {0}? Будет удалено дней: {1}.",
                           "Видалити все раніше {0}? Буде видалено днів: {1}.",
                           "Alles vor {0} entfernen? Gelöschte Tage: {1}.",
                           "Supprimer tout ce qui précède le {0} ? Jours supprimés : {1}."}},
        {"stat.trim.yes", {"Trim", "Обрезать", "Обрізати", "Kürzen", "Couper"}},
        {"stat.ok", {"OK", "ОК", "ОК", "OK", "OK"}},
        {"stat.reset", {"Reset..", "Сбросить..", "Скинути..", "Zurücksetzen..", "Réinitialiser.."}},
        {"stat.reset.ask", {"Delete all counted statistics? The date of the first start is kept. This cannot be undone.",
                            "Удалить всю накопленную статистику? Дата первого запуска сохранится. Отменить это нельзя.",
                            "Видалити всю накопичену статистику? Дата першого запуску збережеться. Скасувати це не можна.",
                            "Die gesamte erfasste Statistik löschen? Das Datum des ersten Starts bleibt. Das lässt sich nicht rückgängig machen.",
                            "Supprimer toutes les statistiques comptées ? La date du premier lancement est conservée. Action irréversible."}},
        {"stat.reset.yes", {"Reset", "Сбросить", "Скинути", "Zurücksetzen", "Réinitialiser"}},
        {"stat.save", {"Save as text..", "Сохранить в текст..", "Зберегти в текст..", "Als Text speichern..", "Enregistrer en texte.."}},
        {"stat.saved", {"Saved.", "Сохранено.", "Збережено.", "Gespeichert.", "Enregistré."}},
        {"stat.failed", {"Could not be written. Try again.", "Записать не удалось. Повторите.", "Записати не вдалося. Повторіть.", "Schreiben fehlgeschlagen. Erneut versuchen.", "Écriture impossible. Réessayez."}},
        {"stat.title", {"Usage statistics", "Статистика использования", "Статистика використання", "Nutzungsstatistik", "Statistiques d'utilisation"}},
        {"stat.starts", {"Starts", "Запуски", "Запуски", "Starts", "Lancements"}},
        {"stat.active", {"Time in front", "Время в работе", "Час у роботі", "Zeit im Vordergrund", "Temps au premier plan"}},
        {"stat.since", {"Counted since", "Подсчёт с", "Підрахунок з", "Gezählt seit", "Comptage depuis"}},
        {"stat.first", {"First start", "Первый запуск", "Перший запуск", "Erster Start", "Premier lancement"}},
        {"stat.firstVersion", {"First version", "Первая версия", "Перша версія", "Erste Version", "Première version"}},
        {"stat.items", {"Items handled", "Обработано элементов", "Оброблено елементів", "Verarbeitete Elemente", "Éléments traités"}},
        {"stat.runTime", {"Time spent: {0}", "Затрачено времени: {0}", "Витрачено часу: {0}", "Aufgewendete Zeit: {0}", "Temps passé : {0}"}},
        {"stat.op.copy", {"Copy", "Копирование", "Копіювання", "Kopieren", "Copie"}},
        {"stat.op.move", {"Move", "Перемещение", "Переміщення", "Verschieben", "Déplacement"}},
        {"stat.op.delete", {"Delete", "Удаление", "Видалення", "Löschen", "Suppression"}},
        {"stat.op.other", {"Other operations", "Другие операции", "Інші операції", "Andere Vorgänge", "Autres opérations"}},
        {"stat.res.done", {"completed", "завершено", "завершено", "abgeschlossen", "terminé"}},
        {"stat.res.stopped", {"stopped", "остановлено", "зупинено", "angehalten", "arrêté"}},
        {"stat.res.failed", {"failed", "с ошибкой", "з помилкою", "fehlgeschlagen", "échoué"}},
        {"stat.kind.user", {"Your own commands", "Ваши команды", "Ваші команди", "Eigene Befehle", "Vos commandes"}},
        {"stat.kind.button", {"Your own bar buttons", "Ваши кнопки панелей", "Ваші кнопки панелей", "Eigene Leistenschaltflächen", "Vos boutons de barre"}},
        {"stat.kind.scenario", {"Scenarios", "Сценарии", "Сценарії", "Szenarien", "Scénarios"}},
        {"stat.kind.other", {"Other", "Другое", "Інше", "Sonstiges", "Autre"}},
        {"stat.launch.Opened", {"Files opened", "Открытые файлы", "Відкриті файли", "Geöffnete Dateien", "Fichiers ouverts"}},
        {"stat.launch.Program", {"Programs started", "Запущенные программы", "Запущені програми", "Gestartete Programme", "Programmes lancés"}},
        {"stat.launch.CommandLine", {"Command line", "Командная строка", "Командний рядок", "Befehlszeile", "Ligne de commande"}},
        {"stat.launch.UserCommand", {"User commands", "Пользовательские команды", "Команди користувача", "Benutzerbefehle", "Commandes utilisateur"}},
        {"stat.launch.ProgramFunction", {"Program functions", "Функции программ", "Функції програм", "Programmfunktionen", "Fonctions de programmes"}},
        {"stat.day.starts", {"starts: {0}", "запусков: {0}", "запусків: {0}", "Starts: {0}", "lancements : {0}"}},
        {"stat.day.active", {"time: {0}", "время: {0}", "час: {0}", "Zeit: {0}", "temps : {0}"}},
        {"stat.day.runs", {"operations: {0}", "операций: {0}", "операцій: {0}", "Vorgänge: {0}", "opérations : {0}"}},
        {"stat.day.items", {"items: {0}", "элементов: {0}", "елементів: {0}", "Elemente: {0}", "éléments : {0}"}},
        {"stat.day.actions", {"actions: {0}", "действий: {0}", "дій: {0}", "Aktionen: {0}", "actions : {0}"}},
        {"stat.day.launches", {"launches: {0}", "запусков из списка: {0}", "запусків зі списку: {0}", "Aufrufe: {0}", "exécutions : {0}"}},
        {"stat.byDay", {"By day", "По дням", "За днями", "Nach Tagen", "Par jour"}},
        {"stat.byAction", {"By action", "По действиям", "За діями", "Nach Aktionen", "Par action"}},
        {"stat.byLaunch", {"Started from the panels", "Запуски из панелей", "Запуски з панелей", "Aus den Fenstern gestartet", "Lancé depuis les panneaux"}},
        {"stat.hours", {"{0} h {1} min", "{0} ч {1} мин", "{0} год {1} хв", "{0} Std. {1} Min.", "{0} h {1} min"}},
        {"stat.minutes", {"{0} min", "{0} мин", "{0} хв", "{0} Min.", "{0} min"}},
        {"stat.seconds", {"{0} s", "{0} с", "{0} с", "{0} s", "{0} s"}},
        {"stat.empty.off", {"Collection is off, so there is nothing to show here.",
                            "Сбор статистики выключен, поэтому здесь нечего показать.",
                            "Збір статистики вимкнено, тому тут нічого показати.",
                            "Die Erfassung ist aus, daher gibt es hier nichts zu zeigen.",
                            "La collecte est désactivée : il n'y a rien à afficher."}},
        {"stat.empty.none", {"Nothing has been counted yet.", "Пока ничего не подсчитано.", "Поки нічого не підраховано.", "Noch wurde nichts gezählt.", "Rien n'a encore été compté."}},
        {"stat.empty.basic", {"Only the main figures are collected, so actions are not counted; choose Full to count them.",
                              "Собираются только основные показатели, действия не считаются; чтобы их считать, выберите «Полная».",
                              "Збираються лише основні показники, дії не рахуються; щоб їх рахувати, виберіть «Повна».",
                              "Es werden nur Hauptwerte erfasst, Aktionen nicht; wählen Sie „Vollständig““, um sie zu zählen.",
                              "Seuls les chiffres principaux sont collectés ; choisissez « Complètes » pour compter les actions."}}
    }

    Friend Function Lookup(key As String, lang As String, ByRef value As String) As Boolean
        Dim row As String() = Nothing
        If key Is Nothing OrElse Not Texts.TryGetValue(key, row) Then Return False
        value = row(Math.Max(0, Array.IndexOf(Order, lang)))
        Return True
    End Function

    Friend Function T(key As String, lang As String) As String
        Dim value As String = Nothing
        Return If(Lookup(key, lang, value), value, key)
    End Function

    Friend Function Missing() As List(Of String)
        Return Texts.Where(Function(p) p.Value.Length <> Order.Length OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) p.Key).ToList()
    End Function

End Module
