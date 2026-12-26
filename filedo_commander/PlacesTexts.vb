Option Strict On
Option Explicit On
Option Infer On

' The words of the network places (FILEDO-0448) in FileDO's five languages: en, ru, uk, de, fr.
' CommanderText.T reads them after the file operation texts. House style: plain "-" and "..". {0} is
' filled by String.Format.
Public Module PlacesTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"msg.waking", {"Waking up {0}..",
                        "Просыпается {0}..",
                        "Прокидається {0}..",
                        "{0} wird aufgeweckt..",
                        "Réveil de {0}.."}},
        {"net.place", {"Network devices",
                       "Устройства в сети",
                       "Пристрої в мережі",
                       "Netzwerkgeräte",
                       "Appareils du réseau"}},
        {"net.openComputer", {"Open {0}", "Открыть {0}", "Відкрити {0}", "{0} öffnen", "Ouvrir {0}"}},
        {"net.connect", {"Connect to a computer..",
                         "Подключить компьютер..",
                         "Підключити комп'ютер..",
                         "Mit einem Computer verbinden..",
                         "Se connecter à un ordinateur.."}},
        {"net.connect.title", {"Computer name, for example \\nas",
                               "Имя компьютера, например \\nas",
                               "Ім'я комп'ютера, наприклад \\nas",
                               "Computername, zum Beispiel \\nas",
                               "Nom de l'ordinateur, par exemple \\nas"}},
        {"net.searching", {"Looking for computers in the network..",
                           "Ищем компьютеры в сети..",
                           "Шукаємо комп'ютери в мережі..",
                           "Computer im Netzwerk werden gesucht..",
                           "Recherche des ordinateurs du réseau.."}},
        {"net.onlyOpened", {"The device list is only for opening: pick a device, then a shared folder",
                            "Список устройств только открывается: выберите устройство, затем общую папку",
                            "Список пристроїв лише відкривається: виберіть пристрій, потім спільну теку",
                            "Die Geräteliste dient nur zum Öffnen: ein Gerät wählen, dann einen freigegebenen Ordner",
                            "La liste des appareils sert seulement à ouvrir : choisissez un appareil, puis un dossier partagé"}},
        {"received.place", {"Received",
                            "Полученные",
                            "Отримані",
                            "Empfangen",
                            "Reçus"}},
        {"vd.menu", {"Virtual disks", "Виртуальные диски", "Віртуальні диски", "Virtuelle Datenträger", "Disques virtuels"}},
        {"vd.reading", {"Reading..", "Чтение..", "Читання..", "Wird gelesen..", "Lecture.."}},
        {"vd.none", {"No registered virtual disks", "Нет зарегистрированных виртуальных дисков", "Немає зареєстрованих віртуальних дисків", "Keine registrierten virtuellen Datenträger", "Aucun disque virtuel enregistré"}},
        {"vd.open", {"Open {0}  {1}", "Открыть {0}  {1}", "Відкрити {0}  {1}", "{0}  {1} öffnen", "Ouvrir {0}  {1}"}},
        {"vd.mount", {"Mount {0}", "Подключить {0}", "Підключити {0}", "{0} einbinden", "Monter {0}"}},
        {"vd.unmount", {"Unmount {0}  {1}", "Отключить {0}  {1}", "Відключити {0}  {1}", "{0}  {1} trennen", "Démonter {0}  {1}"}},
        {"vd.mounting", {"Mounting {0}..", "Подключается {0}..", "Підключається {0}..", "{0} wird eingebunden..", "Montage de {0}.."}},
        {"vd.unmounting", {"Unmounting {0}..", "Отключается {0}..", "Відключається {0}..", "{0} wird getrennt..", "Démontage de {0}.."}},
        {"vd.noList", {"FileDO did not give the list of virtual disks", "FileDO не отдал список виртуальных дисков", "FileDO не віддав список віртуальних дисків", "FileDO hat die Liste der virtuellen Datenträger nicht geliefert", "FileDO n'a pas donné la liste des disques virtuels"}}
    }

    Friend Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If Not Texts.TryGetValue(key, values) Then Return False
        Dim index = Array.IndexOf(Order, lang)
        text = values(If(index < 0 OrElse index >= values.Length, 0, index))
        Return True
    End Function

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
