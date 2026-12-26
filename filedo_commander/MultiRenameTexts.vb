Option Strict On
Option Explicit On
Option Infer On

' The words of the multi-rename window (FILEDO-0701) in FileDO's five languages: en, ru, uk, de, fr.
' The preview's column headers and the ok / same / clash / invalid states are ActionTexts "prog.rename.*".
Public Module MultiRenameTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"mren.preset", {"Preset", "Шаблон", "Шаблон", "Vorlage", "Modèle"}},
        {"mren.preset.custom", {"No preset", "Без шаблона", "Без шаблону", "Keine Vorlage", "Aucun modèle"}},
        {"mren.preset.music", {"Artist and title from music tags", "Исполнитель и название из тегов музыки", "Виконавець і назва з тегів музики", "Interpret und Titel aus Musik-Tags", "Artiste et titre depuis les balises audio"}},
        {"mren.preset.dateTaken", {"Name and date taken", "Имя и дата съёмки", "Назва і дата зйомки", "Name und Aufnahmedatum", "Nom et date de prise de vue"}},
        {"mren.preset.underscores", {"Underscores to spaces", "Подчёркивания в пробелы", "Підкреслення в пробіли", "Unterstriche zu Leerzeichen", "Tirets bas en espaces"}},
        {"mren.preset.lower", {"Lower case", "Нижний регистр", "Нижній регістр", "Kleinbuchstaben", "Minuscules"}},
        {"mren.preset.parent", {"Parent folder name", "Имя родительской папки", "Назва батьківської теки", "Name des übergeordneten Ordners", "Nom du dossier parent"}},
        {"mren.preset.product", {"Product name and version", "Название продукта и версия", "Назва продукту та версія", "Produktname und Version", "Nom et version du produit"}},
        {"mren.nameMask", {"Name mask", "Маска имени", "Маска назви", "Namensmaske", "Masque du nom"}},
        {"mren.extMask", {"Extension mask", "Маска расширения", "Маска розширення", "Erweiterungsmaske", "Masque de l'extension"}},
        {"mren.tokens", {"[N] name, [E] extension, [C] counter, [Y] [M] [D] [h] [m] [s] file date, [T] date taken, [A] artist, [I] title, [P] folder, [PN] product, [V] version, [=provider.field] column value",
                         "[N] имя, [E] расширение, [C] счётчик, [Y] [M] [D] [h] [m] [s] дата файла, [T] дата съёмки, [A] исполнитель, [I] название, [P] папка, [PN] продукт, [V] версия, [=provider.field] значение столбца",
                         "[N] назва, [E] розширення, [C] лічильник, [Y] [M] [D] [h] [m] [s] дата файлу, [T] дата зйомки, [A] виконавець, [I] назва треку, [P] тека, [PN] продукт, [V] версія, [=provider.field] значення стовпця",
                         "[N] Name, [E] Erweiterung, [C] Zähler, [Y] [M] [D] [h] [m] [s] Dateidatum, [T] Aufnahmedatum, [A] Interpret, [I] Titel, [P] Ordner, [PN] Produkt, [V] Version, [=provider.field] Spaltenwert",
                         "[N] nom, [E] extension, [C] compteur, [Y] [M] [D] [h] [m] [s] date du fichier, [T] date de prise de vue, [A] artiste, [I] titre, [P] dossier, [PN] produit, [V] version, [=provider.field] valeur de colonne"}},
        {"mren.insertColumn", {"Insert column..", "Вставить столбец..", "Вставити стовпець..", "Spalte einfügen..", "Insérer une colonne.."}},
        {"mren.find", {"Find", "Найти", "Знайти", "Suchen", "Rechercher"}},
        {"mren.replace", {"Replace with", "Заменить на", "Замінити на", "Ersetzen durch", "Remplacer par"}},
        {"mren.regex", {"Regular expression", "Регулярное выражение", "Регулярний вираз", "Regulärer Ausdruck", "Expression régulière"}},
        {"mren.case", {"Letter case", "Регистр букв", "Регістр літер", "Groß- und Kleinschreibung", "Casse"}},
        {"mren.case.Keep", {"Keep", "Как есть", "Як є", "Beibehalten", "Conserver"}},
        {"mren.case.Lower", {"lower case", "все строчные", "усі малі", "alles klein", "minuscules"}},
        {"mren.case.Upper", {"UPPER CASE", "ВСЕ ПРОПИСНЫЕ", "УСІ ВЕЛИКІ", "ALLES GROSS", "MAJUSCULES"}},
        {"mren.case.Words", {"Each Word Capitalised", "Каждое Слово С Прописной", "Кожне Слово З Великої", "Jedes Wort Groß", "Majuscule À Chaque Mot"}},
        {"mren.case.Sentence", {"First letter capitalised", "Первая буква прописная", "Перша літера велика", "Erster Buchstabe groß", "Première lettre en majuscule"}},
        {"mren.counterStart", {"Counter from", "Счётчик с", "Лічильник з", "Zähler ab", "Compteur à partir de"}},
        {"mren.counterStep", {"Step", "Шаг", "Крок", "Schritt", "Pas"}},
        {"mren.counterWidth", {"Digits", "Цифр", "Цифр", "Stellen", "Chiffres"}},
        {"mren.fixLayout", {"Correct keyboard layout", "Исправить раскладку", "Виправити розкладку", "Tastaturlayout korrigieren", "Corriger la disposition"}},
        {"mren.fixCaps", {"Correct CapsLock", "Исправить CapsLock", "Виправити CapsLock", "Feststelltaste korrigieren", "Corriger Verr. Maj"}},
        {"mren.noCyrFlip", {"Layout and CapsLock correction needs CyrFlip, which was not found", "Для исправления раскладки и CapsLock нужен CyrFlip, он не найден", "Для виправлення розкладки та CapsLock потрібен CyrFlip, його не знайдено", "Die Korrektur von Layout und Feststelltaste braucht CyrFlip, das nicht gefunden wurde", "La correction de disposition et de Verr. Maj nécessite CyrFlip, introuvable"}},
        {"mren.status.missing", {"No value for the mask", "Нет значения для маски", "Немає значення для маски", "Kein Wert für die Maske", "Aucune valeur pour le masque"}},
        {"mren.status.pending", {"Loading column value..", "Загрузка значения столбца..", "Завантаження значення стовпця..", "Spaltenwert wird geladen..", "Chargement de la valeur de colonne.."}},
        {"mren.status.stale", {"Changed or unavailable", "Изменён или недоступен", "Змінений або недоступний", "Geändert oder nicht verfügbar", "Modifié ou indisponible"}},
        {"mren.status.nested", {"Inside a folder of this list", "Внутри папки из этого списка", "Усередині теки з цього списку", "In einem Ordner dieser Liste", "Dans un dossier de cette liste"}}}

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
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
