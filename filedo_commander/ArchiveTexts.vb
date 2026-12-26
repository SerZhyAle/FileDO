Option Strict On
Option Explicit On
Option Infer On

' The words of archives in the panels (FILEDO-0444) in FileDO's five languages: en, ru, uk, de, fr.
' CommanderText.T reads them after the file operation texts. House style: plain "-" and "..". {0}.. are
' filled by String.Format. The archive actions' names are in ActionTexts ("act.arc.*").
Public Module ArchiveTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"arc.noFileDo", {"FileDO's command-line program was not found, so the archive cannot be read",
                          "Не найдена программа командной строки FileDO, архив не прочитать",
                          "Не знайдено програму командного рядка FileDO, архів не прочитати",
                          "Das Befehlszeilenprogramm von FileDO wurde nicht gefunden, das Archiv kann nicht gelesen werden",
                          "Le programme en ligne de commande de FileDO est introuvable, l'archive ne peut pas être lue"}},
        {"arc.unreadable", {"The archive cannot be read: it is damaged, locked with a password or not an archive of this kind", "Архив не читается: он повреждён, защищён паролем или это архив другого вида", "Архів не читається: він пошкоджений, захищений паролем або це архів іншого виду", "Das Archiv kann nicht gelesen werden: es ist beschädigt, mit Kennwort geschützt oder von anderer Art", "L'archive est illisible : elle est endommagée, protégée par mot de passe ou d'un autre type"}},
        {"arc.onlyAdded", {"An archive is only added to: copy files into it with F5, or copy out of it and change the copies", "В архив можно только добавлять: копируйте файлы в него по F5 или скопируйте из него и меняйте копии", "До архіву можна лише додавати: копіюйте файли до нього через F5 або скопіюйте з нього й змінюйте копії", "Zu einem Archiv wird nur hinzugefügt: Dateien mit F5 hineinkopieren oder herauskopieren und die Kopien ändern", "On ne fait qu'ajouter à une archive : copiez-y des fichiers avec F5, ou copiez-les hors d'elle et modifiez les copies"}},
        {"arc.readOnly", {"This archive is read-only: copy out of it with F5", "Этот архив только для чтения: копируйте из него по F5", "Цей архів лише для читання: копіюйте з нього через F5", "Dieses Archiv ist schreibgeschützt: mit F5 herauskopieren", "Cette archive est en lecture seule : copiez-en avec F5"}},
        {"arc.kept", {"Already in the archive and kept as they are: {0}", "Уже есть в архиве и оставлены как есть: {0}", "Вже є в архіві й лишилися як є: {0}", "Schon im Archiv und unverändert: {0}", "Déjà dans l'archive et conservés tels quels : {0}"}},
        {"arc.exists", {"{0} is already there - choose another name", "{0} уже есть - выберите другое имя", "{0} вже є - виберіть іншу назву", "{0} ist schon vorhanden - einen anderen Namen wählen", "{0} existe déjà - choisissez un autre nom"}},
        {"arc.7z.noQueue", {"7-Zip work does not wait in a queue: it started in the background", "Работа 7-Zip не встаёт в очередь: она запущена в фоне", "Робота 7-Zip не стає в чергу: її запущено у фоні", "Arbeit mit 7-Zip wartet in keiner Warteschlange: sie läuft im Hintergrund", "Le travail de 7-Zip n'attend pas dans une file : il a démarré en arrière-plan"}},
        {"arc.7z.failed", {"7-Zip: {0}", "7-Zip: {0}", "7-Zip: {0}", "7-Zip: {0}", "7-Zip : {0}"}},
        {"arc.7z.timeout", {"7-Zip did not end within the time limit and was stopped", "7-Zip не уложился в отведённое время и остановлен", "7-Zip не вклався у відведений час і зупинений", "7-Zip wurde nicht rechtzeitig fertig und wurde angehalten", "7-Zip n'a pas fini dans le délai et a été arrêté"}},
        {"arc.7z.warnings", {"7-Zip ended with warnings: some files may be missing from {0}", "7-Zip закончил с предупреждениями: в {0} могли попасть не все файлы", "7-Zip закінчив із попередженнями: до {0} могли потрапити не всі файли", "7-Zip endete mit Warnungen: in {0} können Dateien fehlen", "7-Zip a fini avec des avertissements : il peut manquer des fichiers dans {0}"}},
        {"arc.sevenZip.hint", {"Opens 7z, rar, tar, gz and iso and packs 7z; version {0}", "Открывает 7z, rar, tar, gz и iso и упаковывает в 7z; версия {0}", "Відкриває 7z, rar, tar, gz та iso і пакує в 7z; версія {0}", "Öffnet 7z, rar, tar, gz und iso und packt 7z; Version {0}", "Ouvre 7z, rar, tar, gz et iso et compresse en 7z ; version {0}"}},
        {"arc.dlg.pack7", {"Pack {0} into the archive (.7z by 7-Zip, .zip by FileDO):", "Упаковать {0} в архив (.7z через 7-Zip, .zip через FileDO):", "Запакувати {0} до архіву (.7z через 7-Zip, .zip через FileDO):", "{0} in das Archiv packen (.7z mit 7-Zip, .zip mit FileDO):", "Compresser {0} dans l'archive (.7z par 7-Zip, .zip par FileDO) :"}},
        {"arc.dlg.packMove7", {"Pack {0} into the archive, then send it to the Recycle Bin:", "Упаковать {0} в архив, затем отправить в корзину:", "Запакувати {0} до архіву, потім надіслати до кошика:", "{0} in das Archiv packen, dann in den Papierkorb:", "Compresser {0} dans l'archive, puis l'envoyer à la corbeille :"}},
        {"arc.betweenArchives", {"From one archive into another does not work: copy to a folder first",
                                 "Из архива в архив не копируется: сначала скопируйте в папку",
                                 "З архіву до архіву не копіюється: спершу скопіюйте до теки",
                                 "Von Archiv zu Archiv geht nicht: zuerst in einen Ordner kopieren",
                                 "D'une archive à une autre, cela ne marche pas : copiez d'abord dans un dossier"}},
        {"arc.filesOnly", {"Only files are added to an archive; folders were left out - pack them with Alt+F5",
                           "В архив добавляются только файлы; папки пропущены - упакуйте их по Alt+F5",
                           "До архіву додаються лише файли; теки пропущено - запакуйте їх через Alt+F5",
                           "Zu einem Archiv kommen nur Dateien; Ordner wurden ausgelassen - mit Alt+F5 packen",
                           "Seuls des fichiers s'ajoutent à une archive ; les dossiers sont ignorés - compressez-les avec Alt+F5"}},
        {"arc.copyFailed", {"The temporary copy could not be made: {0}", "Не удалось сделать временную копию: {0}",
                            "Не вдалося зробити тимчасову копію: {0}", "Die vorübergehende Kopie ließ sich nicht anlegen: {0}",
                            "La copie temporaire n'a pas pu être faite : {0}"}},
        {"arc.run.extract", {"Copying {0} out of the archive to {1}", "Копирование из архива: {0} в {1}", "Копіювання з архіву: {0} до {1}",
                             "Aus dem Archiv kopieren: {0} nach {1}", "Copie hors de l'archive : {0} vers {1}"}},
        {"arc.run.add", {"Adding {0} to {1}", "Добавление в архив: {0} в {1}", "Додавання до архіву: {0} до {1}",
                         "Zum Archiv hinzufügen: {0} zu {1}", "Ajout à l'archive : {0} dans {1}"}},
        {"arc.run.pack", {"Packing {0} into {1}", "Упаковка: {0} в {1}", "Пакування: {0} до {1}", "Packen: {0} in {1}", "Compression : {0} dans {1}"}},
        {"arc.run.packMove", {"Packing {0} into {1}, then to the Recycle Bin", "Упаковка: {0} в {1}, затем в корзину",
                              "Пакування: {0} до {1}, потім до кошика", "Packen: {0} in {1}, dann in den Papierkorb",
                              "Compression : {0} dans {1}, puis vers la corbeille"}},
        {"arc.run.unpack", {"Unpacking {0} to {1}", "Распаковка: {0} в {1}", "Розпакування: {0} до {1}", "Entpacken: {0} nach {1}",
                            "Décompression : {0} vers {1}"}},
        {"arc.run.test", {"Testing {0}", "Проверка архива: {0}", "Перевірка архіву: {0}", "Archiv prüfen: {0}", "Test de l'archive : {0}"}},
        {"arc.dlg.pack", {"Pack {0} into the zip:", "Упаковать {0} в zip:", "Запакувати {0} до zip:", "{0} in das Zip packen:",
                          "Compresser {0} dans le zip :"}},
        {"arc.dlg.packMove", {"Pack {0} into the zip, then send it to the Recycle Bin:", "Упаковать {0} в zip, затем отправить в корзину:",
                              "Запакувати {0} до zip, потім надіслати до кошика:", "{0} in das Zip packen, dann in den Papierkorb:",
                              "Compresser {0} dans le zip, puis l'envoyer à la corbeille :"}},
        {"arc.pack.format", {"Format", "Формат", "Формат", "Format", "Format"}},
        {"arc.pack.zip", {"ZIP (FileDO)", "ZIP (FileDO)", "ZIP (FileDO)", "ZIP (FileDO)", "ZIP (FileDO)"}},
        {"arc.pack.7z", {"7z (7-Zip)", "7z (7-Zip)", "7z (7-Zip)", "7z (7-Zip)", "7z (7-Zip)"}},
        {"arc.pack.compression", {"Compression", "Сжатие", "Стиснення", "Kompression", "Compression"}},
        {"arc.pack.level0", {"no compression", "без сжатия", "без стиснення", "ohne Kompression", "sans compression"}},
        {"arc.pack.level1", {"fastest", "быстрее всего", "найшвидше", "am schnellsten", "le plus rapide"}},
        {"arc.pack.level5", {"normal", "обычное", "звичайне", "normal", "normale"}},
        {"arc.pack.level9", {"smallest archive", "самый маленький архив", "найменший архів", "kleinstes Archiv", "archive la plus petite"}},
        {"arc.pack.volumes", {"Parts of, MiB (blank - one file)", "Части по, МиБ (пусто - один файл)", "Частини по, МіБ (порожньо - один файл)", "Teile zu, MiB (leer - eine Datei)", "Parties de, Mio (vide - un seul fichier)"}},
        {"arc.pack.password", {"Password", "Пароль", "Пароль", "Kennwort", "Mot de passe"}},
        {"arc.pack.to", {"Archive", "Архив", "Архів", "Archiv", "Archive"}},
        {"arc.pack.delete", {"Delete the originals after packing (to the Recycle Bin)", "Удалить исходные файлы и папки после упаковки (в корзину)", "Видалити вихідні файли й папки після пакування (до кошика)", "Originale nach dem Packen löschen (in den Papierkorb)", "Supprimer les originaux après la compression (vers la Corbeille)"}},
        {"arc.pack.unavailable", {"7-Zip is not available. Choose ZIP or install 7-Zip first.", "7-Zip недоступен. Выберите ZIP или сначала установите 7-Zip.", "7-Zip недоступний. Виберіть ZIP або спочатку встановіть 7-Zip.", "7-Zip ist nicht verfügbar. ZIP wählen oder zuerst 7-Zip installieren.", "7-Zip est indisponible. Choisissez ZIP ou installez d'abord 7-Zip."}},
        {"arc.pack.invalid", {"Those archive options are not supported.", "Эти параметры архива не поддерживаются.", "Ці параметри архіву не підтримуються.", "Diese Archiveinstellungen werden nicht unterstützt.", "Ces options d'archive ne sont pas prises en charge."}},
        {"arc.pack.noQueue", {"7-Zip packing does not use queues - choose Background or Start, or switch to ZIP.", "Упаковка 7-Zip не использует очереди - выберите «В фоне» или «Запустить», либо переключитесь на ZIP.", "Пакування 7-Zip не використовує черги - виберіть «У фоні» або «Запустити», або перемкніться на ZIP.", "7-Zip-Packen nutzt keine Warteschlangen - Hintergrund oder Start wählen oder auf ZIP wechseln.", "La compression 7-Zip n'utilise pas de file - choisissez Arrière-plan ou Démarrer, ou passez en ZIP."}},
        {"arc.pack.emptyDestination", {"Enter an archive path first.", "Сначала укажите путь к архиву.", "Спочатку вкажіть шлях до архіву.", "Zuerst einen Archivpfad angeben.", "Indiquez d'abord un chemin d'archive."}},
        {"arc.pack.title", {"Pack: {0}", "Упаковать: {0}", "Запакувати: {0}", "Packen: {0}", "Compresser : {0}"}},
        {"arc.dlg.unpack", {"Unpack {0} to:", "Распаковать {0} в:", "Розпакувати {0} до:", "{0} entpacken nach:", "Décompresser {0} vers :"}},
        {"arc.dlg.ownFolder", {"Into a folder named after each archive", "В папку с именем каждого архива", "До теки з назвою кожного архіву",
                               "In einen Ordner mit dem Namen jedes Archivs", "Dans un dossier au nom de chaque archive"}},
        {"arc.dlg.keep", {"A file already there stays as it is", "Уже существующий файл остаётся как есть", "Наявний файл лишається як є",
                          "Eine vorhandene Datei bleibt, wie sie ist", "Un fichier déjà présent reste tel quel"}},
        {"arc.dlg.replace", {"A file already there goes to the Recycle Bin and is replaced", "Уже существующий файл уходит в корзину и заменяется",
                             "Наявний файл іде до кошика й замінюється", "Eine vorhandene Datei kommt in den Papierkorb und wird ersetzt",
                             "Un fichier déjà présent part à la corbeille et est remplacé"}}
    }

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If Not Texts.TryGetValue(key, values) Then Return False
        Dim index = Array.IndexOf(Order, lang)
        text = values(If(index < 0 OrElse index >= values.Length, 0, index))
        Return True
    End Function

    Public ReadOnly Property Keys As IEnumerable(Of String)
        Get
            Return Texts.Keys
        End Get
    End Property

    Friend Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
            For i = 0 To Math.Min(pair.Value.Length, Order.Length) - 1
                If String.IsNullOrWhiteSpace(pair.Value(i)) Then result.Add(Order(i) & ": " & pair.Key)
            Next
        Next
        Return result
    End Function
End Module
