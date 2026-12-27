Option Strict On
Option Explicit On
Option Infer On

' Commander's own words in FileDO's five languages (SharedPrefs.Languages), in the house style:
' plain "-" and "..". The language itself is FileDO's one value (SharedPrefs.Language), so
' Commander speaks the language FileDO's window speaks.
Public Module CommanderText

    Public ReadOnly Keys As String() = {
        "title", "menu.files", "menu.commands", "menu.show", "menu.help",
        "fkey.f3", "fkey.f4", "fkey.f5", "fkey.f6", "fkey.f7", "fkey.f8", "fkey.exit",
        "panel.left", "panel.right", "commandline", "commandline.hint",
        "list.name", "col.name", "col.ext", "col.size", "col.date",
        "row.parent", "row.folder", "row.file", "row.marked", "row.kind"
    }

    Private ReadOnly Tables As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"en", {"FileDO Commander", "Files", "Commands", "Show", "Help",
                "View", "Edit", "Copy", "Move", "New folder", "Delete", "Exit",
                "Left panel", "Right panel", "Command line",
                "Type a command, file or folder name here",
                "File list", "Name", "Ext", "Size", "Date",
                "Up one level", "folder", "file", "marked", "row"}},
        {"ru", {"FileDO Commander", "Файлы", "Команды", "В_ид", "Справка",
                "Просмотр", "Правка", "Копировать", "Переместить", "Новая папка", "Удалить", "Выход",
                "Левая панель", "Правая панель", "Командная строка",
                "Введите команду, имя файла или папки",
                "Список файлов", "Имя", "Тип", "Размер", "Дата",
                "На уровень выше", "папка", "файл", "отмечен", "строка"}},
        {"uk", {"FileDO Commander", "Файли", "Команди", "В_игляд", "Довідка",
                "Перегляд", "Правка", "Копіювати", "Перемістити", "Нова тека", "Видалити", "Вихід",
                "Ліва панель", "Права панель", "Командний рядок",
                "Введіть команду, ім'я файлу або теки",
                "Список файлів", "Ім'я", "Тип", "Розмір", "Дата",
                "На рівень вище", "тека", "файл", "позначено", "рядок"}},
        {"de", {"FileDO Commander", "Dateien", "Be_fehle", "Ansicht", "Hilfe",
                "Ansehen", "Bearbeiten", "Kopieren", "Verschieben", "Neuer Ordner", "Löschen", "Beenden",
                "Linkes Feld", "Rechtes Feld", "Befehlszeile",
                "Befehl, Datei- oder Ordnernamen hier eingeben",
                "Dateiliste", "Name", "Erw.", "Größe", "Datum",
                "Eine Ebene höher", "Ordner", "Datei", "markiert", "Zeile"}},
        {"fr", {"FileDO Commander", "Fichiers", "Commandes", "Affichage", "A_ide",
                "Voir", "Modifier", "Copier", "Déplacer", "Nouveau dossier", "Supprimer", "Quitter",
                "Panneau gauche", "Panneau droit", "Ligne de commande",
                "Saisissez une commande, un nom de fichier ou de dossier",
                "Liste des fichiers", "Nom", "Ext", "Taille", "Date",
                "Dossier parent", "dossier", "fichier", "marqué", "ligne"}}
    }

    ' The text of a key in a language; English when the language has no table; the key when no table has it.
    Public Function T(key As String, Optional language As String = Nothing) As String
        Dim lang = If(language, SharedPrefs.Language())
        Dim index = Array.IndexOf(Keys, key)
        If index < 0 Then
            ' The caption of a user colour rule is the rule's own name (FILEDO-1541).
            If key IsNot Nothing AndAlso key.StartsWith("colour.", StringComparison.Ordinal) AndAlso PanelScheme.IsUserRuleRole(key.Substring(7)) AndAlso SchemePreview.RuleName IsNot Nothing Then
                Return SchemePreview.RuleName(key.Substring(7))
            End If
            Dim other As String = Nothing
            If PanelTexts.Lookup(key, lang, other) Then Return other
            If ColumnTexts.Lookup(key, lang, other) Then Return other
            If BarTexts.Lookup(key, lang, other) Then Return other
            If CornerTexts.Lookup(key, lang, other) Then Return other
            If UserCommandTexts.Lookup(key, lang, other) Then Return other
            If ActionTexts.Lookup(key, lang, other) Then Return other
            If SettingsTexts.Lookup(key, lang, other) Then Return other
            If RunTexts.Lookup(key, lang, other) Then Return other
            If ArchiveTexts.Lookup(key, lang, other) Then Return other
            If MultiRenameTexts.Lookup(key, lang, other) Then Return other
            If DuplicateTexts.Lookup(key, lang, other) Then Return other
            If ChecksumTexts.Lookup(key, lang, other) Then Return other
            If HoldersTexts.Lookup(key, lang, other) Then Return other
            If TempDirTexts.Lookup(key, lang, other) Then Return other
            If StatisticsTexts.Lookup(key, lang, other) Then Return other
            If SplitTexts.Lookup(key, lang, other) Then Return other
            If SyncTexts.Lookup(key, lang, other) Then Return other
            If SecretTexts.Lookup(key, lang, other) Then Return other
            If PlacesTexts.Lookup(key, lang, other) Then Return other
            If ViewerTexts.Lookup(key, lang, other) Then Return other
            If ExchangeTexts.Lookup(key, lang, other) Then Return other
            If PhoneTexts.Lookup(key, lang, other) Then Return other
            If AddonTexts.Lookup(key, lang, other) Then Return other
            If WorkingListTexts.Lookup(key, lang, other) Then Return other
            If QuickViewTexts.Lookup(key, lang, other) Then Return other
            If BranchViewTexts.Lookup(key, lang, other) Then Return other
            If SearchTexts.Lookup(key, lang, other) Then Return other
            If JobStripTexts.Lookup(key, lang, other) Then Return other
            If ExternalControlTexts.Lookup(key, lang, other) Then Return other
            If PersonalTexts.Lookup(key, lang, other) Then Return other
            If DeclaredActionTexts.Lookup(key, lang, other) Then Return other
            Return key
        End If
        Dim table As String() = Nothing
        If Not Tables.TryGetValue(lang, table) Then table = Tables("en")
        Return table(index)
    End Function

    ' Picks the plural form ("one", "few", or "many") for a count in a UI language:
    ' Slavic 1 / 2-4 (except 11-14) / rest for ru and uk; 1 / rest for en, de and fr.
    Public Function PluralForm(count As Long, Optional language As String = Nothing) As String
        Dim lang = If(language, SharedPrefs.Language()).Trim().ToLowerInvariant()
        Dim dash = lang.IndexOf("-"c)
        If dash > 0 Then lang = lang.Substring(0, dash)
        Dim n = If(count = Long.MinValue, 0L, Math.Abs(count))
        If lang = "ru" OrElse lang = "uk" Then
            Dim mod100 = n Mod 100
            Dim mod10 = n Mod 10
            If mod10 = 1 AndAlso mod100 <> 11 Then Return "one"
            If mod10 >= 2 AndAlso mod10 <= 4 AndAlso (mod100 < 12 OrElse mod100 > 14) Then Return "few"
            Return "many"
        End If
        Return If(n = 1, "one", "many")
    End Function

    ' Every shipped language has a table with one non-empty value per key.
    Friend Function MissingTexts() As List(Of String)
        Dim missing As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim table As String() = Nothing
            If Not Tables.TryGetValue(lang, table) Then
                missing.Add(lang & ": no table")
                Continue For
            End If
            If table.Length <> Keys.Length Then missing.Add(lang & ": " & table.Length & " values for " & Keys.Length & " keys")
            For i = 0 To Math.Min(table.Length, Keys.Length) - 1
                If String.IsNullOrWhiteSpace(table(i)) Then missing.Add(lang & ": " & Keys(i))
            Next
        Next
        missing.AddRange(PanelTexts.Missing())
        missing.AddRange(ColumnTexts.Missing())
        missing.AddRange(BarTexts.Missing())
        missing.AddRange(CornerTexts.Missing())
        missing.AddRange(UserCommandTexts.Missing())
        missing.AddRange(ActionTexts.Missing())
        missing.AddRange(RunTexts.Missing())
        missing.AddRange(JobStripTexts.Missing())
        missing.AddRange(SettingsTexts.Missing())
        missing.AddRange(CommanderKitStrings.Missing())
        missing.AddRange(ViewerTexts.Missing())
        missing.AddRange(ExchangeTexts.Missing())
        missing.AddRange(AddonTexts.Missing())
        missing.AddRange(WorkingListTexts.Missing())
        missing.AddRange(QuickViewTexts.Missing())
        missing.AddRange(BranchViewTexts.Missing())
        missing.AddRange(SearchTexts.Missing())
        missing.AddRange(ExternalControlTexts.Missing())
        missing.AddRange(PersonalTexts.Missing())
        missing.AddRange(MultiRenameTexts.Missing())
        missing.AddRange(DuplicateTexts.Missing())
        missing.AddRange(ChecksumTexts.Missing())
        missing.AddRange(HoldersTexts.Missing())
        missing.AddRange(TempDirTexts.Missing())
        missing.AddRange(StatisticsTexts.Missing())
        missing.AddRange(SplitTexts.Missing())
        missing.AddRange(SyncTexts.Missing())
        missing.AddRange(DeclaredActionTexts.Missing())
        Return missing
    End Function

End Module
