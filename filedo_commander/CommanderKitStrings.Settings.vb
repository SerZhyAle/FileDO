Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model

' The kit 0.15.0 words of Commander's Settings window (FILEDO-0472): "Reset this page", "Export all
' settings" / "Import settings" and "Press a key", in FileDO's five languages: en | ru | uk | de | fr.
Partial Public NotInheritable Class CommanderKitStrings
    Implements IKitResetStrings
    Implements IKitTransferStrings
    Implements IKitKeyTesterStrings

    Private Shared ReadOnly SettingsWords As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"reset_page", {"Reset this page", "Сбросить эту страницу", "Скинути цю сторінку", "Diese Seite zurücksetzen", "Réinitialiser cette page"}},
        {"undo_reset", {"Undo reset", "Отменить сброс", "Скасувати скидання", "Zurücksetzen rückgängig machen", "Annuler la réinitialisation"}},
        {"reset_question", {"Settings on this page that will return to their defaults: {0}.", "Настроек на этой странице вернутся к исходным: {0}.",
                            "Налаштувань на цій сторінці повернуться до початкових: {0}.", "Einstellungen dieser Seite, die auf den Standard zurückgehen: {0}.",
                            "Paramètres de cette page qui reviendront à leur valeur par défaut : {0}."}},
        {"change_line", {"{0}: {1} -> {2}", "{0}: {1} -> {2}", "{0}: {1} -> {2}", "{0}: {1} -> {2}", "{0} : {1} -> {2}"}},
        {"reset_nothing", {"Every setting on this page already has its default.", "Все настройки на этой странице уже исходные.",
                           "Усі налаштування на цій сторінці вже початкові.", "Alle Einstellungen dieser Seite haben schon ihren Standard.",
                           "Tous les paramètres de cette page ont déjà leur valeur par défaut."}},
        {"reset_done", {"Settings reset: {0}.", "Сброшено настроек: {0}.", "Скинуто налаштувань: {0}.", "Zurückgesetzte Einstellungen: {0}.",
                        "Paramètres réinitialisés : {0}."}},
        {"undo_done", {"Settings back as they were: {0} of {1}.", "Возвращено как было: {0} из {1}.", "Повернуто як було: {0} із {1}.",
                       "Wiederhergestellte Einstellungen: {0} von {1}.", "Paramètres rétablis : {0} sur {1}."}},
        {"value_on", {"On", "Включено", "Увімкнено", "Ein", "Activé"}},
        {"value_off", {"Off", "Выключено", "Вимкнено", "Aus", "Désactivé"}},
        {"value_empty", {"(empty)", "(пусто)", "(порожньо)", "(leer)", "(vide)"}},
        {"export", {"Export all settings..", "Экспорт всех настроек..", "Експорт усіх налаштувань..", "Alle Einstellungen exportieren..",
                    "Exporter tous les paramètres.."}},
        {"import", {"Import settings..", "Импорт настроек..", "Імпорт налаштувань..", "Einstellungen importieren..", "Importer des paramètres.."}},
        {"undo_import", {"Undo import", "Отменить импорт", "Скасувати імпорт", "Import rückgängig machen", "Annuler l'importation"}},
        {"export_title", {"Export all settings", "Экспорт всех настроек", "Експорт усіх налаштувань", "Alle Einstellungen exportieren",
                          "Exporter tous les paramètres"}},
        {"export_subject", {"The file is not encrypted. It never holds passwords, folders of this PC, found programs, window positions, caches or history.",
                            "Файл не шифруется. В нём никогда нет паролей, папок этого ПК, найденных программ, положений окон, кэшей и истории.",
                            "Файл не шифрується. У ньому ніколи немає паролів, папок цього ПК, знайдених програм, положень вікон, кешів та історії.",
                            "Die Datei ist nicht verschlüsselt. Sie enthält nie Kennwörter, Ordner dieses PCs, gefundene Programme, Fensterpositionen, Caches oder Verlauf.",
                            "Le fichier n'est pas chiffré. Il ne contient jamais de mots de passe, de dossiers de ce PC, de programmes trouvés, de positions de fenêtres, de caches ni d'historique."}},
        {"export_nothing", {"There is nothing to export.", "Нечего экспортировать.", "Немає чого експортувати.", "Es gibt nichts zu exportieren.",
                            "Il n'y a rien à exporter."}},
        {"export_done", {"Settings exported: {0}.", "Экспортировано настроек: {0}.", "Експортовано налаштувань: {0}.", "Exportierte Einstellungen: {0}.",
                         "Paramètres exportés : {0}."}},
        {"export_failed", {"The file could not be written.", "Не удалось записать файл.", "Не вдалося записати файл.", "Die Datei konnte nicht geschrieben werden.",
                           "Impossible d'écrire le fichier."}},
        {"import_pick_title", {"Import settings", "Импорт настроек", "Імпорт налаштувань", "Einstellungen importieren", "Importer des paramètres"}},
        {"import_pick_subject", {"Choose a settings file. You will see what changes before anything is written.",
                                 "Выберите файл настроек. Перед записью будет показано, что изменится.",
                                 "Виберіть файл налаштувань. Перед записом буде показано, що зміниться.",
                                 "Wählen Sie eine Einstellungsdatei. Vor dem Schreiben sehen Sie, was sich ändert.",
                                 "Choisissez un fichier de paramètres. Vous verrez ce qui change avant toute écriture."}},
        {"refused", {"This file cannot be used as a settings file ({0}). Nothing was changed.",
                     "Этот файл нельзя использовать как файл настроек ({0}). Ничего не изменено.",
                     "Цей файл не можна використати як файл налаштувань ({0}). Нічого не змінено.",
                     "Diese Datei ist keine verwendbare Einstellungsdatei ({0}). Nichts wurde geändert.",
                     "Ce fichier ne peut pas servir de fichier de paramètres ({0}). Rien n'a été modifié."}},
        {"fault_unreadable", {"it cannot be read", "его не удалось прочитать", "його не вдалося прочитати", "nicht lesbar", "illisible"}},
        {"fault_large", {"over 1 MB", "больше 1 МБ", "більше 1 МБ", "über 1 MB", "plus de 1 Mo"}},
        {"fault_text", {"not UTF-8 text", "не текст UTF-8", "не текст UTF-8", "kein UTF-8-Text", "pas du texte UTF-8"}},
        {"fault_format", {"not a settings file", "это не файл настроек", "це не файл налаштувань", "keine Einstellungsdatei", "pas un fichier de paramètres"}},
        {"fault_newer", {"written by a newer version", "записан более новой версией", "записаний новішою версією", "von einer neueren Version geschrieben",
                         "écrit par une version plus récente"}},
        {"import_title", {"Import settings", "Импорт настроек", "Імпорт налаштувань", "Einstellungen importieren", "Importer des paramètres"}},
        {"source_line", {"Written by {0} on {1}.", "Записан программой {0}: {1}.", "Записаний програмою {0}: {1}.", "Geschrieben von {0} am {1}.",
                         "Écrit par {0} le {1}."}},
        {"import_nothing", {"The file would not change any setting.", "Файл не изменит ни одной настройки.", "Файл не змінить жодного налаштування.",
                            "Die Datei würde keine Einstellung ändern.", "Le fichier ne modifierait aucun paramètre."}},
        {"mode", {"How to take it in", "Как применить", "Як застосувати", "Wie übernehmen", "Comment l'appliquer"}},
        {"mode_merge", {"Merge: keep what the file does not mention", "Объединить: сохранить то, чего нет в файле",
                        "Об'єднати: зберегти те, чого немає у файлі", "Zusammenführen: Nicht Erwähntes bleibt",
                        "Fusionner : garder ce que le fichier ne mentionne pas"}},
        {"mode_replace", {"Replace: what the file does not mention returns to its default", "Заменить: то, чего нет в файле, станет исходным",
                          "Замінити: те, чого немає у файлі, стане початковим", "Ersetzen: Nicht Erwähntes geht auf den Standard zurück",
                          "Remplacer : ce que le fichier ne mentionne pas revient à sa valeur par défaut"}},
        {"parts", {"What to take", "Что взять", "Що взяти", "Was übernehmen", "Quoi prendre"}},
        {"part", {"{0} ({1})", "{0} ({1})", "{0} ({1})", "{0} ({1})", "{0} ({1})"}},
        {"replace_only", {"{0}: {1} -> {2} (Replace only)", "{0}: {1} -> {2} (только при замене)", "{0}: {1} -> {2} (лише під час заміни)",
                          "{0}: {1} -> {2} (nur beim Ersetzen)", "{0} : {1} -> {2} (remplacement seulement)"}},
        {"skipped", {"Left out", "Не взято", "Не взято", "Ausgelassen", "Laissé de côté"}},
        {"skip_other", {"Settings of another program, left alone: {0}", "Настройки другой программы, не тронуты: {0}",
                        "Налаштування іншої програми, не зачеплено: {0}", "Einstellungen eines anderen Programms, unberührt: {0}",
                        "Paramètres d'un autre programme, laissés tels quels : {0}"}},
        {"skip_unknown", {"Not used here: {0}", "Здесь не используется: {0}", "Тут не використовується: {0}", "Hier nicht verwendet: {0}",
                          "Non utilisé ici : {0}"}},
        {"skip_bad", {"A value this setting cannot take, left as it is: {0}", "Недопустимое значение, оставлено как есть: {0}",
                      "Неприпустиме значення, залишено як є: {0}", "Ein unzulässiger Wert, unverändert gelassen: {0}",
                      "Une valeur non admise, laissée telle quelle : {0}"}},
        {"skip_clamped", {"Out of range, taken at the nearest allowed value: {0}", "Вне диапазона, взято ближайшее допустимое: {0}",
                          "Поза діапазоном, взято найближче допустиме: {0}", "Außerhalb des Bereichs, nächster erlaubter Wert: {0}",
                          "Hors limites, valeur autorisée la plus proche : {0}"}},
        {"import_button", {"Import ({0})", "Импортировать ({0})", "Імпортувати ({0})", "Importieren ({0})", "Importer ({0})"}},
        {"import_done", {"Settings imported: {0}.", "Импортировано настроек: {0}.", "Імпортовано налаштувань: {0}.", "Importierte Einstellungen: {0}.",
                         "Paramètres importés : {0}."}},
        {"import_failed", {"A setting could not be written. Everything was put back as it was.", "Одну из настроек не удалось записать. Всё возвращено как было.",
                           "Одне з налаштувань не вдалося записати. Усе повернуто як було.",
                           "Eine Einstellung konnte nicht geschrieben werden. Alles wurde zurückgesetzt.",
                           "Un paramètre n'a pas pu être écrit. Tout a été remis comme avant."}},
        {"tester_prompt", {"Press a key..", "Нажмите клавишу..", "Натисніть клавішу..", "Taste drücken..", "Appuyez sur une touche.."}},
        {"tester_nothing", {"{0} does nothing here.", "{0} здесь ничего не делает.", "{0} тут нічого не робить.", "{0} bewirkt hier nichts.",
                            "{0} ne fait rien ici."}},
        {"tester_unreadable", {"This key cannot be tested.", "Эту клавишу нельзя проверить.", "Цю клавішу не можна перевірити.",
                               "Diese Taste kann nicht geprüft werden.", "Cette touche ne peut pas être testée."}}
    }

    ' Every row has five non-empty words (the self-test reads it).
    Friend Shared Function MissingSettingsWords() As List(Of String)
        Return SettingsWords.Where(Function(p) p.Value.Length <> 5 OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) "kit settings: " & p.Key).ToList()
    End Function

    Private Shared Function SW(id As String, ParamArray args As Object()) As String
        Dim row As String() = Nothing
        If Not SettingsWords.TryGetValue(id, row) Then Return id
        Dim idx = LangIndex()
        Dim text = If(idx < row.Length, row(idx), row(0))
        Return If(args.Length = 0, text, String.Format(CultureInfo.CurrentCulture, text, args))
    End Function

    ' ---- Reset this page ----

    Public ReadOnly Property ResetPage As String Implements IKitResetStrings.ResetPage
        Get
            Return SW("reset_page")
        End Get
    End Property

    Public ReadOnly Property UndoReset As String Implements IKitResetStrings.UndoReset
        Get
            Return SW("undo_reset")
        End Get
    End Property

    Public Function ResetQuestion(count As Integer) As String Implements IKitResetStrings.ResetQuestion
        Return SW("reset_question", count)
    End Function

    Public Function ResetChange(caption As String, current As String, target As String) As String Implements IKitResetStrings.ResetChange
        Return SW("change_line", caption, current, target)
    End Function

    Public ReadOnly Property ResetNothing As String Implements IKitResetStrings.ResetNothing
        Get
            Return SW("reset_nothing")
        End Get
    End Property

    Public Function ResetDone(count As Integer) As String Implements IKitResetStrings.ResetDone
        Return SW("reset_done", count)
    End Function

    Public Function UndoDone(restored As Integer, total As Integer) As String Implements IKitResetStrings.UndoDone
        Return SW("undo_done", restored, total)
    End Function

    Public ReadOnly Property ValueOn As String Implements IKitResetStrings.ValueOn
        Get
            Return SW("value_on")
        End Get
    End Property

    Public ReadOnly Property ValueOff As String Implements IKitResetStrings.ValueOff
        Get
            Return SW("value_off")
        End Get
    End Property

    Public ReadOnly Property ValueEmpty As String Implements IKitResetStrings.ValueEmpty
        Get
            Return SW("value_empty")
        End Get
    End Property

    ' ---- Export and import ----

    Public ReadOnly Property ExportCaption As String Implements IKitTransferStrings.ExportCaption
        Get
            Return SW("export")
        End Get
    End Property

    Public ReadOnly Property ImportCaption As String Implements IKitTransferStrings.ImportCaption
        Get
            Return SW("import")
        End Get
    End Property

    Public ReadOnly Property UndoImportCaption As String Implements IKitTransferStrings.UndoImportCaption
        Get
            Return SW("undo_import")
        End Get
    End Property

    Public ReadOnly Property ExportTitle As String Implements IKitTransferStrings.ExportTitle
        Get
            Return SW("export_title")
        End Get
    End Property

    Public ReadOnly Property ExportSubject As String Implements IKitTransferStrings.ExportSubject
        Get
            Return SW("export_subject")
        End Get
    End Property

    Public ReadOnly Property ExportNothing As String Implements IKitTransferStrings.ExportNothing
        Get
            Return SW("export_nothing")
        End Get
    End Property

    Public Function ExportDone(count As Integer) As String Implements IKitTransferStrings.ExportDone
        Return SW("export_done", count)
    End Function

    Public ReadOnly Property ExportFailed As String Implements IKitTransferStrings.ExportFailed
        Get
            Return SW("export_failed")
        End Get
    End Property

    Public ReadOnly Property ImportPickTitle As String Implements IKitTransferStrings.ImportPickTitle
        Get
            Return SW("import_pick_title")
        End Get
    End Property

    Public ReadOnly Property ImportPickSubject As String Implements IKitTransferStrings.ImportPickSubject
        Get
            Return SW("import_pick_subject")
        End Get
    End Property

    Public Function Refused(fault As SettingsDocumentFault, detail As String) As String Implements IKitTransferStrings.Refused
        Dim why As String
        Select Case fault
            Case SettingsDocumentFault.Unreadable : why = SW("fault_unreadable")
            Case SettingsDocumentFault.TooLarge : why = SW("fault_large")
            Case SettingsDocumentFault.NotUtf8 : why = SW("fault_text")
            Case SettingsDocumentFault.NewerVersion : why = SW("fault_newer")
            Case Else : why = SW("fault_format")
        End Select
        If Not String.IsNullOrEmpty(detail) Then why &= ": " & detail
        Return SW("refused", why)
    End Function

    Public ReadOnly Property ImportTitle As String Implements IKitTransferStrings.ImportTitle
        Get
            Return SW("import_title")
        End Get
    End Property

    Public Function SourceLine(producer As String, exportedAt As String) As String Implements IKitTransferStrings.SourceLine
        Return SW("source_line", If(String.IsNullOrEmpty(producer), "?", producer), If(String.IsNullOrEmpty(exportedAt), "?", exportedAt))
    End Function

    Public ReadOnly Property ImportNothing As String Implements IKitTransferStrings.ImportNothing
        Get
            Return SW("import_nothing")
        End Get
    End Property

    Public ReadOnly Property ModeCaption As String Implements IKitTransferStrings.ModeCaption
        Get
            Return SW("mode")
        End Get
    End Property

    Public ReadOnly Property ModeMerge As String Implements IKitTransferStrings.ModeMerge
        Get
            Return SW("mode_merge")
        End Get
    End Property

    Public ReadOnly Property ModeReplace As String Implements IKitTransferStrings.ModeReplace
        Get
            Return SW("mode_replace")
        End Get
    End Property

    Public ReadOnly Property PartsCaption As String Implements IKitTransferStrings.PartsCaption
        Get
            Return SW("parts")
        End Get
    End Property

    Public Function PartCaption(title As String, count As Integer) As String Implements IKitTransferStrings.PartCaption
        Return SW("part", title, count)
    End Function

    Public Function ChangeLine(caption As String, current As String, target As String) As String Implements IKitTransferStrings.ChangeLine
        Return SW("change_line", caption, current, target)
    End Function

    Public Function ReplaceOnlyLine(caption As String, current As String, target As String) As String Implements IKitTransferStrings.ReplaceOnlyLine
        Return SW("replace_only", caption, current, target)
    End Function

    Public ReadOnly Property SkippedCaption As String Implements IKitTransferStrings.SkippedCaption
        Get
            Return SW("skipped")
        End Get
    End Property

    Public Function SkipText(reason As SkipReason, subject As String) As String Implements IKitTransferStrings.SkipText
        Select Case reason
            Case SkipReason.OtherProduct : Return SW("skip_other", subject)
            Case SkipReason.BadValue : Return SW("skip_bad", subject)
            Case SkipReason.Clamped : Return SW("skip_clamped", subject)
            Case Else : Return SW("skip_unknown", subject)
        End Select
    End Function

    Public Function ImportButton(count As Integer) As String Implements IKitTransferStrings.ImportButton
        Return SW("import_button", count)
    End Function

    Public Function ImportDone(count As Integer) As String Implements IKitTransferStrings.ImportDone
        Return SW("import_done", count)
    End Function

    Public ReadOnly Property ImportFailed As String Implements IKitTransferStrings.ImportFailed
        Get
            Return SW("import_failed")
        End Get
    End Property

    Public Function UndoImportDone(restored As Integer, total As Integer) As String Implements IKitTransferStrings.UndoImportDone
        Return SW("undo_done", restored, total)
    End Function

    ' ---- Press a key ----

    Public ReadOnly Property TesterPrompt As String Implements IKitKeyTesterStrings.TesterPrompt
        Get
            Return SW("tester_prompt")
        End Get
    End Property

    Public Function TesterNothing(key As String) As String Implements IKitKeyTesterStrings.TesterNothing
        Return SW("tester_nothing", key)
    End Function

    Public ReadOnly Property TesterUnreadable As String Implements IKitKeyTesterStrings.TesterUnreadable
        Get
            Return SW("tester_unreadable")
        End Get
    End Property

End Class
