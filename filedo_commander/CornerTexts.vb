Option Strict On
Option Explicit On
Option Infer On

' The texts of the bottom bar's corners (FILEDO-0974), in the portfolio's five shell languages.
Public Module CornerTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"corner.set.basic", {"Basic", "Базовый", "Базовий", "Basis", "De base"}},
        {"corner.set.full", {"Full", "Полный", "Повний", "Voll", "Complet"}},
        {"corner.set.none", {"Nothing", "Ничего", "Нічого", "Nichts", "Rien"}},
        {"corner.set.basicButton", {"Basic set", "Базовый набор", "Базовий набір", "Basis-Satz", "Jeu de base"}},
        {"corner.set.fullButton", {"Full set", "Полный набор", "Повний набір", "Voller Satz", "Jeu complet"}},
        {"corner.set.picture", {"Picture of the bottom bar", "Вид нижней панели", "Вигляд нижньої панелі", "Bild der unteren Leiste", "Aperçu de la barre du bas"}},
        {"corner.set.faded", {"Faded marks show only when they have something to say.", "Бледные значки появляются, только когда им есть что сообщить.", "Бліді значки з'являються, лише коли їм є що повідомити.", "Blasse Zeichen erscheinen nur, wenn sie etwas zu melden haben.", "Les repères pâles n'apparaissent que lorsqu'ils ont quelque chose à dire."}},
        {"corner.title", {"Corners of the bottom bar", "Углы нижней панели", "Кути нижньої панелі", "Ecken der unteren Leiste", "Coins de la barre du bas"}},
        {"row.layout.corners", {"Corners of the bottom bar", "Углы нижней панели", "Кути нижньої панелі", "Ecken der unteren Leiste", "Coins de la barre du bas"}},
        {"corner.choose", {"Choose..", "Выбрать..", "Вибрати..", "Auswählen..", "Choisir.."}},
        {"corner.left", {"Left corner", "Левый угол", "Лівий кут", "Linke Ecke", "Coin gauche"}},
        {"corner.right", {"Right corner", "Правый угол", "Правий кут", "Rechte Ecke", "Coin droit"}},
        {"corner.language", {"Keyboard and language", "Клавиатура и язык", "Клавіатура та мова", "Tastatur und Sprache", "Clavier et langue"}},
        {"corner.add", {"Add a button..", "Добавить кнопку..", "Додати кнопку..", "Schaltfläche hinzufügen..", "Ajouter un bouton.."}},
        {"corner.add.command", {"Command..", "Команда..", "Команда..", "Befehl..", "Commande.."}},
        {"corner.add.program", {"Program or file..", "Программа или файл..", "Програма або файл..", "Programm oder Datei..", "Programme ou fichier.."}},
        {"corner.add.folder", {"Folder..", "Папка..", "Тека..", "Ordner..", "Dossier.."}},
        {"corner.add.chain", {"Saved chain..", "Сохранённая цепочка..", "Збережений ланцюжок..", "Gespeicherte Kette..", "Chaîne enregistrée.."}},
        {"corner.add.own", {"Own command", "Своя команда", "Власна команда", "Eigener Befehl", "Commande personnelle"}},
        {"corner.up", {"Up", "Выше", "Вище", "Nach oben", "Monter"}},
        {"corner.down", {"Down", "Ниже", "Нижче", "Nach unten", "Descendre"}},
        {"corner.toOther", {"Move to the other corner", "Перенести в другой угол", "Перенести в інший кут", "In die andere Ecke verschieben", "Déplacer vers l'autre coin"}},
        {"corner.hide", {"Hide", "Скрыть", "Сховати", "Ausblenden", "Masquer"}},
        {"corner.settings", {"Corner settings..", "Настройка углов..", "Налаштування кутів..", "Ecken einstellen..", "Réglage des coins.."}},
        {"corner.help", {"Help", "Справка", "Довідка", "Hilfe", "Aide"}},
        {"corner.close", {"Close", "Закрыть", "Закрити", "Schließen", "Fermer"}},
        {"corner.more", {"More of the corners", "Остальное из углов", "Решта з кутів", "Weitere aus den Ecken", "Autres éléments des coins"}},
        {"corner.on", {"On", "Включено", "Увімкнено", "Ein", "Activé"}},
        {"corner.mark.jobs", {"All jobs and their speed", "Все задания и их скорость", "Усі завдання та їхня швидкість", "Alle Aufträge und ihr Tempo", "Toutes les tâches et leur débit"}},
        {"corner.mark.undo", {"Undo the last step", "Отменить последний шаг", "Скасувати останній крок", "Letzten Schritt zurücknehmen", "Annuler la dernière étape"}},
        {"corner.mark.list", {"Working list", "Рабочий список", "Робочий список", "Arbeitsliste", "Liste de travail"}},
        {"corner.mark.devices", {"Commands from other devices", "Команды с других устройств", "Команди з інших пристроїв", "Befehle von anderen Geräten", "Commandes d'autres appareils"}},
        {"corner.mark.admin", {"Administrator", "Администратор", "Адміністратор", "Administrator", "Administrateur"}},
        {"corner.mark.network", {"Network speed", "Скорость сети", "Швидкість мережі", "Netzwerktempo", "Débit du réseau"}},
        {"corner.mark.disk", {"Disk speed of the active panel", "Скорость диска активной панели", "Швидкість диска активної панелі", "Datenträgertempo der aktiven Seite", "Débit du disque du panneau actif"}},
        {"corner.mark.load", {"Processor and memory", "Процессор и память", "Процесор і пам’ять", "Prozessor und Speicher", "Processeur et mémoire"}},
        {"corner.mark.clock", {"Clock and battery", "Часы и батарея", "Годинник і батарея", "Uhr und Akku", "Horloge et batterie"}},
        {"corner.mark.availability", {"Availability (CyrFlip)", "Доступность (CyrFlip)", "Доступність (CyrFlip)", "Erreichbarkeit (CyrFlip)", "Disponibilité (CyrFlip)"}},
        {"corner.mark.clip", {"Files on the clipboard", "Файлы в буфере обмена", "Файли в буфері обміну", "Dateien in der Zwischenablage", "Fichiers dans le presse-papiers"}},
        {"corner.mark.history", {"Clipboard history (CyrFlip)", "История буфера (CyrFlip)", "Історія буфера (CyrFlip)", "Zwischenablageverlauf (CyrFlip)", "Historique du presse-papiers (CyrFlip)"}},
        {"corner.clip.tip.cut", {"Cut files: {0}, from {1}. Click - paste, list or empty.", "Вырезано файлов: {0}, из {1}. Щелчок - вставить, список или очистить.", "Вирізано файлів: {0}, з {1}. Клацання - вставити, список або очистити.", "Ausgeschnittene Dateien: {0}, aus {1}. Klick - einfügen, Liste oder leeren.", "Fichiers coupés : {0}, depuis {1}. Clic - coller, liste ou vider."}},
        {"corner.clip.tip.copy", {"Copied files: {0}, from {1}. Click - paste, list or empty.", "Скопировано файлов: {0}, из {1}. Щелчок - вставить, список или очистить.", "Скопійовано файлів: {0}, з {1}. Клацання - вставити, список або очистити.", "Kopierte Dateien: {0}, aus {1}. Klick - einfügen, Liste oder leeren.", "Fichiers copiés : {0}, depuis {1}. Clic - coller, liste ou vider."}},
        {"corner.clip.several", {"several folders", "нескольких папок", "кількох тек", "mehreren Ordnern", "plusieurs dossiers"}},
        {"corner.clip.paste", {"Paste here", "Вставить сюда", "Вставити сюди", "Hier einfügen", "Coller ici"}},
        {"corner.clip.list", {"Show the list", "Показать список", "Показати список", "Liste anzeigen", "Afficher la liste"}},
        {"corner.clip.more", {"and {0} more", "и ещё {0}", "і ще {0}", "und {0} weitere", "et {0} de plus"}},
        {"corner.clip.empty", {"Empty the clipboard", "Очистить буфер обмена", "Очистити буфер обміну", "Zwischenablage leeren", "Vider le presse-papiers"}},
        {"corner.clip.busy", {"Another program holds the clipboard. Try again.", "Буфер обмена занят другой программой. Повторите.", "Буфер обміну зайнятий іншою програмою. Спробуйте ще.", "Ein anderes Programm hält die Zwischenablage. Erneut versuchen.", "Un autre programme occupe le presse-papiers. Réessayez."}},
        {"corner.history.tip", {"Clipboard history of CyrFlip. Click - open it.", "История буфера обмена CyrFlip. Щелчок - открыть.", "Історія буфера обміну CyrFlip. Клацання - відкрити.", "Zwischenablageverlauf von CyrFlip. Klick - öffnen.", "Historique du presse-papiers de CyrFlip. Clic - l'ouvrir."}},
        {"corner.mark.launches", {"Started programs", "История запусков", "Історія запусків", "Gestartete Programme", "Programmes lancés"}},
        {"corner.launches.tip", {"History of started programs. Click - open it.", "История запуска программ. Щелчок - открыть.", "Історія запуску програм. Клацання - відкрити.", "Verlauf gestarteter Programme. Klick - öffnen.", "Historique des programmes lancés. Clic - l'ouvrir."}},
        {"corner.history.pause", {"Pause recording", "Приостановить запись", "Призупинити запис", "Aufzeichnung anhalten", "Suspendre l'enregistrement"}},
        {"corner.history.resume", {"Resume recording", "Возобновить запись", "Відновити запис", "Aufzeichnung fortsetzen", "Reprendre l'enregistrement"}},
        {"corner.history.off", {"The clipboard history is switched off in CyrFlip (settings, Clipboard).", "История буфера выключена в CyrFlip (настройки, Буфер обмена).", "Історію буфера вимкнено в CyrFlip (налаштування, Буфер обміну).", "Der Zwischenablageverlauf ist in CyrFlip ausgeschaltet (Einstellungen, Zwischenablage).", "L'historique du presse-papiers est désactivé dans CyrFlip (réglages, Presse-papiers)."}},
        {"corner.notes.off", {"Quick notes are switched off in CyrFlip (settings, Quick notes).", "Быстрые заметки выключены в CyrFlip (настройки, Быстрые заметки).", "Швидкі нотатки вимкнено в CyrFlip (налаштування, Швидкі нотатки).", "Schnellnotizen sind in CyrFlip ausgeschaltet (Einstellungen, Schnellnotizen).", "Les notes rapides sont désactivées dans CyrFlip (réglages)."}},
        {"corner.symbols.off", {"The symbols palette is switched off in CyrFlip (settings, Symbols).", "Палитра символов выключена в CyrFlip (настройки, Символы).", "Палітру символів вимкнено в CyrFlip (налаштування, Символи).", "Die Symbolpalette ist in CyrFlip ausgeschaltet (Einstellungen, Symbole).", "La palette de symboles est désactivée dans CyrFlip (réglages, Symboles)."}},
        {"corner.startup.off", {"This edition of CyrFlip has no window of programs that start with Windows.", "В этой редакции CyrFlip нет окна программ, запускаемых вместе с Windows.", "У цій редакції CyrFlip немає вікна програм, що запускаються разом із Windows.", "Diese CyrFlip-Ausgabe hat kein Fenster für Autostart-Programme.", "Cette édition de CyrFlip n'a pas de fenêtre des programmes au démarrage de Windows."}},
        {"corner.avail.tip", {"Availability: answer {0}, answer slowly or partly {1}, do not answer {2}.", "Доступность: отвечают {0}, отвечают медленно или частично {1}, не отвечают {2}.", "Доступність: відповідають {0}, відповідають повільно або частково {1}, не відповідають {2}.", "Erreichbarkeit: antworten {0}, langsam oder teilweise {1}, keine Antwort {2}.", "Disponibilité : répondent {0}, lentement ou en partie {1}, sans réponse {2}."}},
        {"corner.avail.checked", {"Last check at {0}.", "Последняя проверка в {0}.", "Остання перевірка о {0}.", "Letzte Prüfung um {0}.", "Dernière vérification à {0}."}},
        {"corner.avail.unknown", {"Availability is not known.", "Доступность неизвестна.", "Доступність невідома.", "Erreichbarkeit ist unbekannt.", "Disponibilité inconnue."}},
        {"corner.avail.stopped", {"CyrFlip is not running. Click - start it.", "CyrFlip не запущен. Щелчок - запустить.", "CyrFlip не запущено. Клацання - запустити.", "CyrFlip läuft nicht. Klick - starten.", "CyrFlip n'est pas lancé. Clic - le démarrer."}},
        {"corner.avail.module", {"The traffic light is switched off in CyrFlip (settings, Traffic light). Click - open it.", "Светофор выключен в CyrFlip (настройки, Светофор). Щелчок - открыть.", "Світлофор вимкнено в CyrFlip (налаштування, Світлофор). Клацання - відкрити.", "Die Ampel ist in CyrFlip ausgeschaltet (Einstellungen, Ampel). Klick - öffnen.", "Le feu de disponibilité est désactivé dans CyrFlip (réglages). Clic - ouvrir."}},
        {"corner.avail.switch", {"CyrFlip does not let other programs ask (settings, External control). Click - open it.", "CyrFlip не разрешает другим программам спрашивать (настройки, Внешнее управление). Щелчок - открыть.", "CyrFlip не дозволяє іншим програмам питати (налаштування, Зовнішнє керування). Клацання - відкрити.", "CyrFlip erlaubt anderen Programmen keine Anfragen (Einstellungen, Externe Steuerung). Klick - öffnen.", "CyrFlip n'autorise pas les autres programmes à interroger (réglages, Contrôle externe). Clic - ouvrir."}},
        {"corner.avail.old", {"This CyrFlip is too old to give the summary. Update it. Click - open CyrFlip.", "Эта версия CyrFlip ещё не отдаёт сводку. Обновите её. Щелчок - открыть CyrFlip.", "Ця версія CyrFlip ще не віддає зведення. Оновіть її. Клацання - відкрити CyrFlip.", "Dieses CyrFlip liefert noch keine Übersicht. Bitte aktualisieren. Klick - CyrFlip öffnen.", "Ce CyrFlip est trop ancien pour donner le résumé. Mettez-le à jour. Clic - ouvrir CyrFlip."}},
        {"corner.avail.failed", {"CyrFlip did not give an answer. Click - open it.", "CyrFlip не дал ответа. Щелчок - открыть.", "CyrFlip не дав відповіді. Клацання - відкрити.", "CyrFlip hat nicht geantwortet. Klick - öffnen.", "CyrFlip n'a pas répondu. Clic - l'ouvrir."}},
        {"corner.avail.checkNow", {"Check now", "Проверить сейчас", "Перевірити зараз", "Jetzt prüfen", "Vérifier maintenant"}},
        {"corner.avail.open", {"Open CyrFlip", "Открыть CyrFlip", "Відкрити CyrFlip", "CyrFlip öffnen", "Ouvrir CyrFlip"}},
        {"corner.avail.checkOnBoard", {"CyrFlip cannot check these places by command. Check them on its board.", "CyrFlip не может проверить эти места по команде. Проверьте на его доске.", "CyrFlip не може перевірити ці місця за командою. Перевірте на його дошці.", "CyrFlip kann diese Ziele nicht per Befehl prüfen. Prüfen Sie sie auf seiner Tafel.", "CyrFlip ne peut pas vérifier ces cibles par commande. Vérifiez sur son tableau."}},
        {"corner.avail.checkFailed", {"CyrFlip did not check.", "CyrFlip не выполнил проверку.", "CyrFlip не виконав перевірку.", "CyrFlip hat nicht geprüft.", "CyrFlip n'a pas vérifié."}},
        {"corner.network.tip",{"Network: down {0}, up {1}. Adapters: {2}. Click - Windows network settings.", "Сеть: приём {0}, отдача {1}. Адаптеры: {2}. Щелчок - параметры сети Windows.", "Мережа: приймання {0}, віддача {1}. Адаптери: {2}. Клацання - параметри мережі Windows.", "Netzwerk: Empfang {0}, Senden {1}. Adapter: {2}. Klick - Windows-Netzwerkeinstellungen.", "Réseau : réception {0}, envoi {1}. Cartes : {2}. Clic - paramètres réseau de Windows."}},
        {"corner.network.none", {"No network connection. Click - Windows network settings.", "Нет подключения к сети. Щелчок - параметры сети Windows.", "Немає підключення до мережі. Клацання - параметри мережі Windows.", "Keine Netzwerkverbindung. Klick - Windows-Netzwerkeinstellungen.", "Aucune connexion réseau. Clic - paramètres réseau de Windows."}},
        {"corner.disk.tip", {"Disk {0}: read {1}, write {2}. Click - Task Manager.", "Диск {0}: чтение {1}, запись {2}. Щелчок - диспетчер задач.", "Диск {0}: читання {1}, запис {2}. Клацання - диспетчер завдань.", "Datenträger {0}: Lesen {1}, Schreiben {2}. Klick - Task-Manager.", "Disque {0} : lecture {1}, écriture {2}. Clic - Gestionnaire des tâches."}},
        {"corner.disk.none", {"The active panel shows no disk. Click - Task Manager.", "Активная панель не показывает диск. Щелчок - диспетчер задач.", "Активна панель не показує диск. Клацання - диспетчер завдань.", "Die aktive Seite zeigt keinen Datenträger. Klick - Task-Manager.", "Le panneau actif n'affiche aucun disque. Clic - Gestionnaire des tâches."}},
        {"corner.load.tip", {"Processor {0}, memory {1}. Click - Task Manager.", "Процессор {0}, память {1}. Щелчок - диспетчер задач.", "Процесор {0}, пам’ять {1}. Клацання - диспетчер завдань.", "Prozessor {0}, Speicher {1}. Klick - Task-Manager.", "Processeur {0}, mémoire {1}. Clic - Gestionnaire des tâches."}},
        {"corner.clock.battery", {"battery {0}", "батарея {0}", "батарея {0}", "Akku {0}", "batterie {0}"}},
        {"corner.clock.power", {"Power settings", "Параметры питания", "Параметри живлення", "Energieeinstellungen", "Paramètres d'alimentation"}},
        {"corner.clock.always", {"Show outside full screen too", "Показывать и не в полном экране", "Показувати й не в повному екрані", "Auch außerhalb des Vollbilds zeigen", "Afficher aussi hors plein écran"}},
        {"corner.jobs.tip", {"Jobs running or waiting: {0}. Click - jobs and queues.", "Заданий выполняется или ждёт: {0}. Щелчок - задания и очереди.", "Завдань виконується або чекає: {0}. Клацання - завдання та черги.", "Laufende oder wartende Aufträge: {0}. Klick - Aufträge und Warteschlangen.", "Tâches en cours ou en attente : {0}. Clic - tâches et files."}},
        {"corner.jobs.left", {"Time left of the longest: {0}.", "До конца самого долгого: {0}.", "До кінця найдовшого: {0}.", "Restzeit des längsten: {0}.", "Temps restant de la plus longue : {0}."}},
        {"corner.list.tip", {"Working list '{0}', items: {1}. Click - open it.", "Рабочий список «{0}», элементов: {1}. Щелчок - открыть.", "Робочий список «{0}», елементів: {1}. Клацання - відкрити.", "Arbeitsliste '{0}', Einträge: {1}. Klick - öffnen.", "Liste de travail « {0} », éléments : {1}. Clic - ouvrir."}},
        {"corner.devices.tip", {"This PC accepts commands from your other devices. Click - External control.", "Этот ПК принимает команды с других ваших устройств. Щелчок - Внешнее управление.", "Цей ПК приймає команди з інших ваших пристроїв. Клацання - Зовнішнє керування.", "Dieser PC nimmt Befehle von Ihren anderen Geräten an. Klick - Externe Steuerung.", "Ce PC accepte les commandes de vos autres appareils. Clic - Contrôle externe."}},
        {"corner.admin.tip", {"Commander runs as administrator. Click - what this means.", "Commander запущен от имени администратора. Щелчок - что это значит.", "Commander запущено від імені адміністратора. Клацання - що це означає.", "Commander läuft als Administrator. Klick - was das bedeutet.", "Commander s'exécute en tant qu'administrateur. Clic - ce que cela signifie."}},
        {"corner.admin.note", {"Run as administrator: whatever Commander does here has full rights on this PC.", "Запуск от администратора: всё, что Commander делает здесь, выполняется с полными правами на этом ПК.", "Запуск від адміністратора: усе, що Commander робить тут, виконується з повними правами на цьому ПК.", "Als Administrator gestartet: alles, was Commander hier tut, hat volle Rechte auf diesem PC.", "Lancé en administrateur : tout ce que Commander fait ici a les pleins droits sur ce PC."}},
        {"corner.lang.tip", {"Typing language: {0}.", "Язык ввода: {0}.", "Мова введення: {0}.", "Eingabesprache: {0}.", "Langue de saisie : {0}."}},
        {"corner.lang.caps", {"CapsLock is on.", "CapsLock включён.", "CapsLock увімкнено.", "Die Feststelltaste ist ein.", "Verr. Maj est activé."}},
        {"corner.lang.click", {"Click - next language.", "Щелчок - следующий язык.", "Клацання - наступна мова.", "Klick - nächste Sprache.", "Clic - langue suivante."}}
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
        If Not Order.SequenceEqual(SharedPrefs.Languages) Then result.Add("corner texts: language order differs from SharedPrefs.Languages")
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
        Next
        Return result
    End Function

End Module
