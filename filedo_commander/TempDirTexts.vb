Option Strict On
Option Explicit On
Option Infer On

' The texts of the "TEMP folder" window (FILEDO-1298).
Public Module TempDirTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"tmp.reading", {"Reading..", "Чтение..", "Читання..", "Wird gelesen..", "Lecture.."}},
        {"tmp.working", {"Changing TEMP..", "Меняю TEMP..", "Змінюю TEMP..", "TEMP wird geändert..", "Modification de TEMP.."}},
        {"tmp.now", {"TEMP is now: {0}", "Сейчас TEMP: {0}", "Зараз TEMP: {0}", "TEMP ist jetzt: {0}", "TEMP est actuellement : {0}"}},
        {"tmp.notSet", {"not set for your account (Windows uses {0})", "для вашей учётной записи не задана (Windows берёт {0})", "для вашого облікового запису не задана (Windows бере {0})", "für Ihr Konto nicht gesetzt (Windows nimmt {0})", "non défini pour votre compte (Windows utilise {0})"}},
        {"tmp.drive", {"Drive {0} ({1}), free: {2}", "Диск {0} ({1}), свободно: {2}", "Диск {0} ({1}), вільно: {2}", "Laufwerk {0} ({1}), frei: {2}", "Lecteur {0} ({1}), libre : {2}"}},
        {"tmp.driveRow", {"{0}  {1}, free {2} of {3}", "{0}  {1}, свободно {2} из {3}", "{0}  {1}, вільно {2} з {3}", "{0}  {1}, frei {2} von {3}", "{0}  {1}, libre {2} sur {3}"}},
        {"tmp.drives", {"Local drives, fastest first:", "Локальные диски, сначала быстрые:", "Локальні диски, спочатку швидкі:", "Lokale Laufwerke, schnellste zuerst:", "Lecteurs locaux, les plus rapides d'abord :"}},
        {"tmp.target", {"New TEMP folder (new or empty):", "Новая папка TEMP (новая или пустая):", "Нова тека TEMP (нова або порожня):", "Neuer TEMP-Ordner (neu oder leer):", "Nouveau dossier TEMP (nouveau ou vide) :"}},
        {"tmp.choose", {"Choose folder..", "Выбрать папку..", "Вибрати теку..", "Ordner wählen..", "Choisir un dossier.."}},
        {"tmp.move", {"Move TEMP there", "Перенести TEMP туда", "Перенести TEMP туди", "TEMP dorthin verlegen", "Déplacer TEMP ici"}},
        {"tmp.restore", {"Return the previous TEMP", "Вернуть прежний TEMP", "Повернути попередній TEMP", "Vorherigen TEMP zurücksetzen", "Rétablir le TEMP précédent"}},
        {"tmp.openOld", {"Open the old folder", "Открыть старую папку", "Відкрити стару теку", "Alten Ordner öffnen", "Ouvrir l'ancien dossier"}},
        {"tmp.note", {"Files stay in the old folder. Programs already running keep it until you restart them or sign out.",
                      "Файлы остаются в старой папке. Уже запущенные программы пользуются ею, пока их не перезапустить или не выйти из системы.",
                      "Файли залишаються в старій теці. Уже запущені програми користуються нею, доки їх не перезапустити або не вийти з системи.",
                      "Die Dateien bleiben im alten Ordner. Bereits laufende Programme verwenden ihn bis zu ihrem Neustart oder bis zur Abmeldung.",
                      "Les fichiers restent dans l'ancien dossier. Les programmes déjà lancés le gardent jusqu'à leur redémarrage ou la fermeture de session."}},
        {"tmp.askMove", {"Move your TEMP folder to {0}?", "Перенести вашу папку TEMP в {0}?", "Перенести вашу теку TEMP до {0}?", "Ihren TEMP-Ordner nach {0} verlegen?", "Déplacer votre dossier TEMP vers {0} ?"}},
        {"tmp.askRestore", {"Return the previous TEMP folder? With nothing saved, the Windows default is used.", "Вернуть прежнюю папку TEMP? Если ничего не сохранено, будет взята папка Windows по умолчанию.", "Повернути попередню теку TEMP? Якщо нічого не збережено, буде взято типову теку Windows.", "Vorherigen TEMP-Ordner zurücksetzen? Ist nichts gespeichert, gilt der Windows-Standard.", "Rétablir le dossier TEMP précédent ? Sans sauvegarde, la valeur par défaut de Windows est utilisée."}},
        {"tmp.done", {"TEMP changed.", "TEMP изменён.", "TEMP змінено.", "TEMP wurde geändert.", "TEMP a été modifié."}},
        {"tmp.unread", {"Could not read the TEMP settings: {0}", "Не удалось прочитать настройки TEMP: {0}", "Не вдалося прочитати налаштування TEMP: {0}", "TEMP-Einstellungen nicht lesbar: {0}", "Impossible de lire les réglages TEMP : {0}"}},
        {"tmp.failed", {"TEMP was not changed as asked: {0}", "Изменить TEMP не удалось: {0}", "Змінити TEMP не вдалося: {0}", "TEMP wurde nicht wie gewünscht geändert: {0}", "TEMP n'a pas été modifié comme demandé : {0}"}},
        {"tmp.ref.network", {"The folder is on a network drive. TEMP needs a drive inside this computer.", "Папка на сетевом диске. Для TEMP нужен диск внутри этого компьютера.", "Тека на мережевому диску. Для TEMP потрібен диск усередині цього комп'ютера.", "Der Ordner liegt auf einem Netzlaufwerk. TEMP braucht ein eingebautes Laufwerk.", "Le dossier est sur un lecteur réseau. TEMP exige un disque interne."}},
        {"tmp.ref.external", {"This drive is removable, optical, virtual or a RAM disk. TEMP needs a disk inside this computer.", "Это съёмный, оптический, виртуальный или RAM-диск. Для TEMP нужен диск внутри этого компьютера.", "Це знімний, оптичний, віртуальний або RAM-диск. Для TEMP потрібен диск усередині цього комп'ютера.", "Dies ist ein Wechsel-, optisches, virtuelles oder RAM-Laufwerk. TEMP braucht ein eingebautes Laufwerk.", "Ce lecteur est amovible, optique, virtuel ou en RAM. TEMP exige un disque interne."}},
        {"tmp.ref.subst", {"This drive letter only points to a folder (subst). Choose a real drive.", "Эта буква диска лишь указывает на папку (subst). Выберите настоящий диск.", "Ця літера диска лише вказує на теку (subst). Виберіть справжній диск.", "Dieser Laufwerksbuchstabe verweist nur auf einen Ordner (subst). Wählen Sie ein echtes Laufwerk.", "Cette lettre ne désigne qu'un dossier (subst). Choisissez un vrai lecteur."}},
        {"tmp.ref.fileSystem", {"The drive is not NTFS or ReFS, so the folder cannot be made private.", "Диск не NTFS и не ReFS, поэтому папку нельзя сделать личной.", "Диск не NTFS і не ReFS, тому теку не можна зробити особистою.", "Das Laufwerk ist weder NTFS noch ReFS; der Ordner kann nicht privat gemacht werden.", "Le lecteur n'est ni NTFS ni ReFS : le dossier ne peut pas être rendu privé."}},
        {"tmp.ref.root", {"A whole drive cannot be TEMP. Choose a folder on it.", "Весь диск не может быть TEMP. Выберите на нём папку.", "Увесь диск не може бути TEMP. Виберіть на ньому теку.", "Ein ganzes Laufwerk kann nicht TEMP sein. Wählen Sie einen Ordner darauf.", "Un lecteur entier ne peut pas servir de TEMP. Choisissez un dossier."}},
        {"tmp.ref.system", {"This folder belongs to Windows or to FileDO. Choose another one.", "Эта папка принадлежит Windows или FileDO. Выберите другую.", "Ця тека належить Windows або FileDO. Виберіть іншу.", "Dieser Ordner gehört zu Windows oder FileDO. Wählen Sie einen anderen.", "Ce dossier appartient à Windows ou à FileDO. Choisissez-en un autre."}},
        {"tmp.ref.link", {"This folder is a link to another place. Choose a real folder.", "Эта папка - ссылка на другое место. Выберите настоящую папку.", "Ця тека - посилання на інше місце. Виберіть справжню теку.", "Dieser Ordner ist eine Verknüpfung. Wählen Sie einen echten Ordner.", "Ce dossier est un lien vers un autre emplacement. Choisissez un vrai dossier."}},
        {"tmp.ref.owner", {"Another account owns this folder. Choose a new one.", "Папка принадлежит другой учётной записи. Выберите новую.", "Тека належить іншому обліковому запису. Виберіть нову.", "Der Ordner gehört einem anderen Konto. Wählen Sie einen neuen.", "Ce dossier appartient à un autre compte. Choisissez-en un nouveau."}},
        {"tmp.ref.notEmpty", {"The folder is not empty. TEMP needs a new or empty folder.", "Папка не пуста. Для TEMP нужна новая или пустая папка.", "Тека не порожня. Для TEMP потрібна нова або порожня тека.", "Der Ordner ist nicht leer. TEMP braucht einen neuen oder leeren Ordner.", "Le dossier n'est pas vide. TEMP exige un dossier nouveau ou vide."}},
        {"tmp.ref.isFile", {"This is a file, not a folder.", "Это файл, а не папка.", "Це файл, а не тека.", "Dies ist eine Datei, kein Ordner.", "C'est un fichier, pas un dossier."}},
        {"tmp.ref.chars", {"A TEMP folder path cannot contain % or ;.", "В пути папки TEMP не должно быть % и ;.", "У шляху теки TEMP не повинно бути % та ;.", "Ein TEMP-Pfad darf weder % noch ; enthalten.", "Le chemin de TEMP ne peut contenir ni % ni ;."}},
        {"tmp.ref.unverified", {"FileDO could not check this folder, so TEMP stays as it was.", "FileDO не смог проверить эту папку, поэтому TEMP не изменён.", "FileDO не зміг перевірити цю теку, тому TEMP не змінено.", "FileDO konnte den Ordner nicht prüfen; TEMP bleibt unverändert.", "FileDO n'a pas pu vérifier ce dossier : TEMP reste inchangé."}}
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
