Option Strict On
Option Explicit On
Option Infer On

' Personal access mode, "My devices", link screen, quiet notices, and offered-folders words
' (FILEDO-1648, WINDOW.md 0.29 and 0.41 section 6, PERSONAL-ACCESS-WORDS.md) in FileDO's five languages:
' en, ru, uk, de, fr. CommanderText.T reads them too.
' Column order here is en, ru, uk, de, fr (note: PERSONAL-ACCESS-WORDS.md lists ru before en).
' House style: plain "-" and "..", Russian "ё". Placeholders {deviceName}, {n}, {program}, {code},
' and {drive} are preserved verbatim in every language. No mode jargon ("paranoid" never appears).
Public Module PersonalTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"my-devices", {"My devices", "Мои устройства", "Мої пристрої", "Meine Geräte", "Mes appareils"}},
        {"my-devices-add", {"Add device", "Добавить устройство", "Додати пристрій", "Gerät hinzufügen", "Ajouter un appareil"}},
        {"my-devices-open-files", {"Open files", "Открыть файлы", "Відкрити файли", "Dateien öffnen", "Ouvrir les fichiers"}},
        {"my-devices-control", {"Control", "Управлять", "Керувати", "Steuern", "Contrôler"}},
        {"my-devices-remove", {"Remove", "Удалить", "Вилучити", "Entfernen", "Retirer"}},
        {"my-devices-remove-title", {"Remove {deviceName} from your devices?",
                                     "Удалить {deviceName} из ваших устройств?",
                                     "Вилучити {deviceName} із ваших пристроїв?",
                                     "{deviceName} aus Ihren Geräten entfernen?",
                                     "Retirer {deviceName} de vos appareils ?"}},
        {"my-devices-remove-body", {"It will no longer open your files. To bring it back you will have to link it again.",
                                    "Оно больше не сможет открывать ваши файлы. Чтобы вернуть его, нужно будет связать его снова.",
                                    "Він більше не зможе відкривати ваші файли. Щоб повернути його, потрібно буде пов'язати його знову.",
                                    "Es kann Ihre Dateien nicht mehr öffnen. Um es zurückzubringen, müssen Sie es erneut verknüpfen.",
                                    "Il ne pourra plus ouvrir vos fichiers. Pour le remettre, vous devrez l'associer de nouveau."}},
        {"my-devices-removed-done", {"{deviceName} was removed from your devices.",
                                     "Устройство {deviceName} удалено из ваших устройств.",
                                     "Пристрій {deviceName} вилучено з ваших пристроїв.",
                                     "{deviceName} wurde aus Ihren Geräten entfernt.",
                                     "{deviceName} a été retiré de vos appareils."}},
        {"my-devices-empty", {"No linked devices yet. Add a device to open its files and control it.",
                              "Связанных устройств пока нет. Добавьте устройство, чтобы открывать его файлы и управлять им.",
                              "Пов'язаних пристроїв поки немає. Додайте пристрій, щоб відкривати його файли й керувати ним.",
                              "Noch keine verknüpften Geräte. Fügen Sie ein Gerät hinzu, um seine Dateien zu öffnen und es zu steuern.",
                              "Aucun appareil associé pour le moment. Ajoutez un appareil pour ouvrir ses fichiers et le contrôler."}},
        {"my-devices-upgrade-offer", {"Make your devices work together without questions",
                                      "Сделать так, чтобы ваши устройства работали вместе без вопросов",
                                      "Зробити так, щоб ваші пристрої працювали разом без запитань",
                                      "Ihre Geräte ohne Nachfragen zusammenarbeiten lassen",
                                      "Faire fonctionner vos appareils ensemble sans questions"}},
        {"my-devices-update-device", {"Update the program on this device to link it",
                                      "Обновите программу на этом устройстве, чтобы связать его",
                                      "Оновіть програму на цьому пристрої, щоб пов'язати його",
                                      "Aktualisieren Sie das Programm auf diesem Gerät, um es zu verknüpfen",
                                      "Mettez à jour le programme sur cet appareil pour l'associer"}},
        {"my-devices-server-update", {"This server needs an update for personal mode. The program keeps working as before.",
                                      "Серверу нужно обновление для личного режима. Программа продолжает работать как раньше.",
                                      "Серверу потрібне оновлення для особистого режиму. Програма продовжує працювати як раніше.",
                                      "Dieser Server benötigt ein Update für den persönlichen Modus. Das Programm arbeitet wie bisher weiter.",
                                      "Ce serveur nécessite une mise à jour pour le mode personnel. Le programme continue de fonctionner comme avant."}},
        {"my-devices-log", {"Recent requests", "Последние запросы", "Останні запити", "Letzte Anfragen", "Demandes récentes"}},
        {"access-mode", {"Access mode", "Режим доступа", "Режим доступу", "Zugriffsmodus", "Mode d'accès"}},
        {"access-mode.personal", {"Personal", "Личный", "Особистий", "Persönlich", "Personnel"}},
        {"access-mode.strict", {"Strict", "Строгий", "Суворий", "Streng", "Strict"}},
        {"access-mode-note", {"Personal mode lets your linked devices open files and run commands without questions. Strict mode asks and checks each permission.",
                              "В личном режиме связанные устройства открывают файлы и выполняют команды без вопросов. В строгом режиме каждое разрешение проверяется и запрашивается отдельно.",
                              "В особистому режимі пов'язані пристрої відкривають файли й виконують команди без запитань. У суворому режимі кожен дозвіл перевіряється і запитується окремо.",
                              "Im persönlichen Modus können Ihre verknüpften Geräte Dateien öffnen und Befehle ohne Nachfragen ausführen. Im strengen Modus wird jede Berechtigung einzeln abgefragt und geprüft.",
                              "Le mode personnel permet à vos appareils associés d'ouvrir des fichiers et d'exécuter des commandes sans questions. Le mode strict demande et vérifie chaque autorisation."}},
        {"link-screen", {"Link a device", "Связать устройство", "Пов'язати пристрій", "Gerät verknüpfen", "Associer un appareil"}},
        {"link-opt-in-note", {"Your linked devices will be able to open the files on this one and control it.",
                              "Ваши связанные устройства смогут открывать файлы на этом устройстве и управлять им.",
                              "Ваші пов'язані пристрої зможуть відкривати файли на цьому пристрої та керувати ним.",
                              "Ihre verknüpften Geräte können die Dateien auf diesem Gerät öffnen und es steuern.",
                              "Vos appareils associés pourront ouvrir les fichiers de cet appareil et le contrôler."}},
        {"link-qr", {"Scan this QR code on the new device.",
                     "Отсканируйте этот QR-код на новом устройстве.",
                     "Відскануйте цей QR-код на новому пристрої.",
                     "Scannen Sie diesen QR-Code auf dem neuen Gerät.",
                     "Scannez ce code QR sur le nouvel appareil."}},
        {"link-file-save", {"Save link file", "Сохранить файл связки", "Зберегти файл зв'язки", "Verknüpfungsdatei speichern", "Enregistrer le fichier d'association"}},
        {"link-file-open", {"Open link file", "Открыть файл связки", "Відкрити файл зв'язки", "Verknüpfungsdatei öffnen", "Ouvrir le fichier d'association"}},
        {"link-sas-prompt", {"Add {deviceName} to your devices?",
                             "Добавить {deviceName} в ваши устройства?",
                             "Додати {deviceName} до ваших пристроїв?",
                             "{deviceName} zu Ihren Geräten hinzufügen?",
                             "Ajouter {deviceName} à vos appareils ?"}},
        {"link-sas-code", {"Check that both devices show the same 6-digit code: {code}",
                           "Проверьте, что на обоих устройствах один и тот же 6-значный код: {code}",
                           "Перевірте, що на обох пристроях однаковий 6-значний код: {code}",
                           "Prüfen Sie, ob beide Geräte denselben 6-stelligen Code anzeigen: {code}",
                           "Vérifiez que les deux appareils affichent le même code à 6 chiffres : {code}"}},
        {"link-confirm", {"Link this device", "Связать это устройство", "Пов'язати цей пристрій", "Dieses Gerät verknüpfen", "Associer cet appareil"}},
        {"notice-device-added", {"{deviceName} was added to your devices.",
                                 "Устройство {deviceName} добавлено в ваши устройства.",
                                 "Пристрій {deviceName} додано до ваших пристроїв.",
                                 "{deviceName} wurde zu Ihren Geräten hinzugefügt.",
                                 "{deviceName} a été ajouté à vos appareils."}},
        {"notice-devices-added", {"Added to your devices: {n}.",
                                  "Добавлено в ваши устройства: {n}.",
                                  "Додано до ваших пристроїв: {n}.",
                                  "Zu Ihren Geräten hinzugefügt: {n}.",
                                  "Ajoutés à vos appareils : {n}."}},
        {"notice-device-added-remove", {"Remove", "Удалить", "Вилучити", "Entfernen", "Retirer"}},
        {"notice-devices-added-show", {"Show", "Показать", "Показати", "Anzeigen", "Afficher"}},
        {"notice-same-pc-joined", {"{program} on this device joined your devices.",
                                   "Программа {program} на этом устройстве присоединилась к вашим устройствам.",
                                   "Програма {program} на цьому пристрої приєдналася до ваших пристроїв.",
                                   "{program} auf diesem Gerät ist Ihren Geräten beigetreten.",
                                   "{program} sur cet appareil a rejoint vos appareils."}},
        {"notice-same-pc-undo", {"Undo", "Отменить", "Скасувати", "Rückgängig", "Annuler"}},
        {"offered-screen", {"What is open to my devices", "Что открыто моим устройствам", "Що відкрито моїм пристроям", "Was für meine Geräte geöffnet ist", "Ce qui est ouvert à mes appareils"}},
        {"offered-list", {"Offered drives and folders", "Открытые диски и папки", "Відкриті диски й теки", "Freigegebene Laufwerke und Ordner", "Lecteurs et dossiers ouverts"}},
        {"offered-add-drive", {"Add drive", "Добавить диск", "Додати диск", "Laufwerk hinzufügen", "Ajouter un lecteur"}},
        {"offered-add-folder", {"Add folder", "Добавить папку", "Додати теку", "Ordner hinzufügen", "Ajouter un dossier"}},
        {"offered-rename", {"Rename", "Переименовать", "Перейменувати", "Umbenennen", "Renommer"}},
        {"offered-read-only", {"Read only", "Только чтение", "Лише читання", "Schreibgeschützt", "Lecture seule"}},
        {"offered-remove", {"Remove", "Удалить", "Вилучити", "Entfernen", "Retirer"}},
        {"offered-add-all-drives", {"Add all drives", "Добавить все диски", "Додати всі диски", "Alle Laufwerke hinzufügen", "Ajouter tous les lecteurs"}},
        {"offered-show-all-drives", {"Show all drives again", "Снова показывать все диски", "Знову показувати всі диски", "Alle Laufwerke wieder anzeigen", "Afficher à nouveau tous les lecteurs"}},
        {"offered-show-all-storages", {"Show all storages again", "Снова показывать все хранилища", "Знову показувати всі сховища", "Alle Speicher wieder anzeigen", "Afficher à nouveau tous les stockages"}},
        {"offered-new-drive-offer", {"New drive connected: {drive}. Add it?",
                                     "Подключён новый диск: {drive}. Добавить его?",
                                     "Під'єднано новий диск: {drive}. Додати його?",
                                     "Neues Laufwerk verbunden: {drive}. Hinzufügen?",
                                     "Nouveau lecteur connecté : {drive}. L'ajouter ?"}},
        {"offered-empty", {"Nothing is open to your linked devices.",
                           "Вашим связанным устройствам ничего не открыто.",
                           "Вашим пов'язаним пристроям нічого не відкрито.",
                           "Für Ihre verknüpften Geräte ist nichts geöffnet.",
                           "Rien n'est ouvert à vos appareils associés."}},
        {"my-devices-relink-note", {"This device fell out of your linked devices and can no longer open them. Link it again.",
                                    "Это устройство выпало из списка ваших связанных устройств и больше не может их открывать. Свяжите его снова.",
                                    "Цей пристрій випав зі списку ваших пов'язаних пристроїв і більше не може їх відкривати. Пов'яжіть його знову.",
                                    "Dieses Gerät ist aus Ihren verknüpften Geräten herausgefallen und kann sie nicht mehr öffnen. Verknüpfen Sie es erneut.",
                                    "Cet appareil a quitté vos appareils associés et ne peut plus les ouvrir. Associez-le de nouveau."}},
        {"my-devices-relink", {"Link again", "Связать снова", "Пов'язати знову", "Erneut verknüpfen", "Associer de nouveau"}},
        {"link-add-mine", {"This device is already mine: add another",
                           "Это устройство уже моё: добавить другое",
                           "Цей пристрій уже мій: додати інший",
                           "Dieses Gerät gehört schon dazu: ein weiteres hinzufügen",
                           "Cet appareil est déjà à moi : en ajouter un autre"}},
        {"link-join-mine", {"Join this device to my devices",
                            "Присоединить это устройство к моим",
                            "Приєднати цей пристрій до моїх",
                            "Dieses Gerät mit meinen Geräten verbinden",
                            "Joindre cet appareil à mes appareils"}}
    }

    ' The text of a key in a language; English when the language has no table; the key when no table has it.
    Public Function T(key As String, Optional language As String = Nothing) As String
        Dim text As String = Nothing
        If Lookup(key, If(language, SharedPrefs.Language()), text) Then Return text
        Return key
    End Function

    ' Replaces one named placeholder (e.g. "{deviceName}", "{n}") in the localized string for key.
    Public Function Format(key As String, language As String, placeholder As String, value As String) As String
        Dim template = T(key, language)
        If String.IsNullOrEmpty(placeholder) Then Return template
        Return template.Replace(placeholder, If(value, ""), StringComparison.Ordinal)
    End Function

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If key Is Nothing OrElse Not Texts.TryGetValue(key, values) Then Return False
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
