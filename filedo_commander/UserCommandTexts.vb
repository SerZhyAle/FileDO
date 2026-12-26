Option Strict On
Option Explicit On
Option Infer On

' The words of the user commands (FILEDO-0432) in FileDO's five languages: en, ru, uk, de, fr.
' CommanderText.T reads them after the bar texts. House style: plain "-" and "..". {0} is filled by
' String.Format.
Public Module UserCommandTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"ucmd.missing", {"{0} was not found. Check the program of this user command.",
                          "{0} не найдена. Проверьте программу этой пользовательской команды.",
                          "{0} не знайдено. Перевірте програму цієї команди користувача.",
                          "{0} wurde nicht gefunden. Prüfen Sie das Programm dieses Benutzerbefehls.",
                          "{0} est introuvable. Vérifiez le programme de cette commande utilisateur."}},
        {"ucmd.batchPercent", {"{0} cannot be passed to a .bat or .cmd file safely: the name holds a % sign or a quote.",
                               "{0} нельзя безопасно передать в .bat или .cmd: в имени есть знак % или кавычка.",
                               "{0} не можна безпечно передати в .bat або .cmd: у назві є знак % або лапки.",
                               "{0} kann nicht sicher an eine .bat- oder .cmd-Datei übergeben werden: Der Name enthält ein %-Zeichen oder ein Anführungszeichen.",
                               "{0} ne peut pas être passé sans risque à un fichier .bat ou .cmd : le nom contient un signe % ou un guillemet."}},
        {"ucmd.tooLong", {"The command is longer than Windows allows. Use a list file (%L or %UL) instead of %S.",
                          "Команда длиннее, чем позволяет Windows. Используйте файл-список (%L или %UL) вместо %S.",
                          "Команда довша, ніж дозволяє Windows. Використайте файл-список (%L або %UL) замість %S.",
                          "Der Befehl ist länger, als Windows erlaubt. Verwenden Sie eine Listendatei (%L oder %UL) statt %S.",
                          "La commande dépasse la longueur permise par Windows. Utilisez un fichier liste (%L ou %UL) au lieu de %S."}},
        {"ucmd.copyFailed", {"The items could not be copied to a temporary place: {0}",
                             "Не удалось скопировать объекты во временное место: {0}",
                             "Не вдалося скопіювати об'єкти в тимчасове місце: {0}",
                             "Die Elemente konnten nicht an einen temporären Ort kopiert werden: {0}",
                             "Impossible de copier les éléments dans un emplacement temporaire : {0}"}},
        {"ucmd.previewTitle", {"Run {0}", "Запуск {0}", "Запуск {0}", "{0} ausführen", "Exécuter {0}"}},
        {"ucmd.previewLabel", {"The parameters that will be passed. Change them if needed:",
                               "Параметры, которые будут переданы. Измените их, если нужно:",
                               "Параметри, які буде передано. Змініть їх, якщо потрібно:",
                               "Die Parameter, die übergeben werden. Ändern Sie sie bei Bedarf:",
                               "Les paramètres qui seront passés. Modifiez-les si besoin :"}},
        {"ucmd.previewRun", {"Run", "Запустить", "Запустити", "Ausführen", "Exécuter"}},
        {"ucmd.menuTitle", {"User menu", "Меню пользователя", "Меню користувача", "Benutzermenü", "Menu utilisateur"}},
        {"ucmd.none", {"No user commands fit these items", "Нет пользовательских команд для этих объектов",
                       "Немає команд користувача для цих об'єктів", "Kein Benutzerbefehl passt zu diesen Elementen",
                       "Aucune commande utilisateur ne convient à ces éléments"}},
        {"ucmd.helper.7zip", {"7-Zip: add to an archive", "7-Zip: добавить в архив", "7-Zip: додати до архіву", "7-Zip: zu einem Archiv hinzufügen", "7-Zip : ajouter à une archive"}},
        {"ucmd.helper.bcompare", {"Beyond Compare: compare with the other panel", "Beyond Compare: сравнить с другой панелью",
                                  "Beyond Compare: порівняти з іншою панеллю", "Beyond Compare: mit dem anderen Feld vergleichen",
                                  "Beyond Compare : comparer avec l'autre panneau"}},
        {"ucmd.helper.everything", {"Everything: search in this folder", "Everything: искать в этой папке", "Everything: шукати в цій теці",
                                    "Everything: in diesem Ordner suchen", "Everything : chercher dans ce dossier"}},
        {"ucmd.helper.potplayer", {"PotPlayer: play", "PotPlayer: воспроизвести", "PotPlayer: відтворити", "PotPlayer: abspielen", "PotPlayer : lire"}},
        {"ucmd.helper.sumatra", {"SumatraPDF: open", "SumatraPDF: открыть", "SumatraPDF: відкрити", "SumatraPDF: öffnen", "SumatraPDF : ouvrir"}},
        {"ucmd.helper.notepadpp", {"Notepad++: edit", "Notepad++: редактировать", "Notepad++: редагувати", "Notepad++: bearbeiten", "Notepad++ : modifier"}}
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
        If Not Order.SequenceEqual(SharedPrefs.Languages) Then result.Add("user command texts: language order differs from SharedPrefs.Languages")
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
            If pair.Value.Any(Function(v) String.IsNullOrWhiteSpace(v)) Then result.Add(pair.Key & ": empty value")
        Next
        For Each id In HelperPrograms.Ids
            If Not Texts.ContainsKey("ucmd." & id) Then result.Add("ucmd." & id & ": no text")
        Next
        Return result
    End Function

End Module
