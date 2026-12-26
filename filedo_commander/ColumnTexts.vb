Option Strict On
Option Explicit On
Option Infer On

' Five-language text table for Commander column views, custom column headers, and column menus (FILEDO-1524).
' House style: plain "-" and "..", Russian "ё". Order matches SharedPrefs.Languages (en, ru, uk, de, fr).
Public Module ColumnTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"colview.folderSizes", {"Folder sizes and dates", "Размеры папок и даты", "Розміри тек і дати", "Ordnergrößen und Daten", "Tailles des dossiers et dates"}},
        {"colview.photoDateSize", {"Photo date taken and size", "Дата съёмки и размер фото", "Дата зйомки й розмір фото", "Aufnahmedatum und Fotogröße", "Date de prise et taille photo"}},
        {"colview.musicTags", {"Music tags", "Музыкальные теги", "Музичні теги", "Musik-Tags", "Tags musicaux"}},
        {"colview.videoInfo", {"Video info", "Сведения о видео", "Відомості про відео", "Videoinfos", "Infos vidéo"}},
        {"colview.photoExif", {"Photo EXIF", "EXIF фото", "EXIF фото", "Foto-EXIF", "EXIF photo"}},
        {"colview.pdfInfo", {"PDF info", "Сведения о PDF", "Відомості про PDF", "PDF-Infos", "Infos PDF"}},
        {"colview.textEncoding", {"Text encoding", "Кодировка текста", "Кодування тексту", "Textkodierung", "Encodage du texte"}},
        {"colview.ebooks", {"E-books", "Электронные книги", "Електронні книги", "E-Books", "Livres numériques"}},
        {"colview.crcVersion", {"CRC and version", "CRC и версия", "CRC і версія", "CRC und Version", "CRC et version"}},
        {"colview.hardLinks", {"Hard links", "Жёсткие ссылки", "Жорсткі посилання", "Harte Links", "Liens physiques"}},
        {"colview.dates", {"Dates", "Даты", "Дати", "Daten", "Dates"}},
        {"colview.links", {"Links", "Ссылки", "Посилання", "Links", "Liens"}},
        {"colview.shortcutTargets", {"Shortcut targets", "Цели ярлыков", "Цілі ярликів", "Verknüpfungsziele", "Cibles de raccourcis"}},
        {"colview.comments", {"Comments", "Комментарии", "Коментарі", "Kommentare", "Commentaires"}},
        {"col.folderSize", {"Folder size", "Размер папки", "Розмір теки", "Ordnergröße", "Taille du dossier"}},
        {"col.dateTaken", {"Date taken", "Дата съёмки", "Дата зйомки", "Aufnahmedatum", "Date de prise"}},
        {"col.dimensions", {"Dimensions", "Размеры", "Розміри", "Abmessungen", "Dimensions"}},
        {"col.artist", {"Artist", "Исполнитель", "Виконавець", "Interpret", "Artiste"}},
        {"col.title", {"Title", "Название", "Назва", "Titel", "Titre"}},
        {"col.album", {"Album", "Альбом", "Альбом", "Album", "Album"}},
        {"col.year", {"Year", "Год", "Рік", "Jahr", "Année"}},
        {"col.track", {"Track", "Трек", "Трек", "Titel-Nr.", "Piste"}},
        {"col.genre", {"Genre", "Жанр", "Жанр", "Genre", "Genre"}},
        {"col.resolution", {"Resolution", "Разрешение", "Роздільність", "Auflösung", "Résolution"}},
        {"col.duration", {"Duration", "Длительность", "Тривалість", "Dauer", "Durée"}},
        {"col.fps", {"FPS", "Кадров/с", "Кадрів/с", "FPS", "FPS"}},
        {"col.codec", {"Codec", "Кодек", "Кодек", "Codec", "Codec"}},
        {"col.bitDepth", {"Bit depth", "Глубина цвета", "Глибина кольору", "Farbtiefe", "Profondeur"}},
        {"col.camera", {"Camera", "Камера", "Камера", "Kamera", "Appareil"}},
        {"col.iso", {"ISO", "ISO", "ISO", "ISO", "ISO"}},
        {"col.exposure", {"Exposure", "Выдержка", "Витримка", "Belichtung", "Exposition"}},
        {"col.pages", {"Pages", "Страниц", "Сторінок", "Seiten", "Pages"}},
        {"col.author", {"Author", "Автор", "Автор", "Autor", "Auteur"}},
        {"col.encoding", {"Encoding", "Кодировка", "Кодування", "Kodierung", "Encodage"}},
        {"col.lineEnding", {"Line end", "Концы строк", "Кінці рядків", "Zeilenende", "Fin de ligne"}},
        {"col.crc32", {"CRC32", "CRC32", "CRC32", "CRC32", "CRC32"}},
        {"col.sha256", {"SHA-256", "SHA-256", "SHA-256", "SHA-256", "SHA-256"}},
        {"col.fileVersion", {"Version", "Версия", "Версія", "Version", "Version"}},
        {"col.hardLinks", {"Hard links", "Жёстких ссылок", "Жорстких посилань", "Harte Links", "Liens physiques"}},
        {"col.linkType", {"Link type", "Тип ссылки", "Тип посилання", "Link-Typ", "Type de lien"}},
        {"col.linkTarget", {"Target", "Цель", "Ціль", "Ziel", "Cible"}},
        {"col.shortcutTarget", {"Shortcut target", "Цель ярлыка", "Ціль ярлика", "Verknüpfungsziel", "Cible du raccourci"}},
        {"col.shortcutArgs", {"Arguments", "Аргументы", "Аргументи", "Argumente", "Arguments"}},
        {"col.created", {"Created", "Создан", "Створено", "Erstellt", "Créé"}},
        {"col.accessed", {"Accessed", "Открыт", "Відкрито", "Letzter Zugriff", "Accédé"}},
        {"col.comment", {"Comment", "Комментарий", "Коментар", "Kommentar", "Commentaire"}},
        {"colmenu.more", {"More column views", "Ещё наборы столбцов", "Ще набори стовпців", "Weitere Spaltenansichten", "Plus de vues de colonnes"}},
        {"colmenu.resetWidths", {"Reset column widths", "Сбросить ширину столбцов", "Скинути ширину стовпців", "Spaltenbreiten zurücksetzen", "Réinitialiser les largeurs de colonnes"}},
        {"colop.contains", {"contains", "содержит", "містить", "enthält", "contient"}},
        {"colop.not-contains", {"does not contain", "не содержит", "не містить", "enthält nicht", "ne contient pas"}},
        {"colop.equals", {"equals", "равно", "дорівнює", "ist gleich", "égal à"}},
        {"colop.not-equals", {"does not equal", "не равно", "не дорівнює", "ist nicht gleich", "différent de"}},
        {"colop.starts-with", {"starts with", "начинается с", "починається з", "beginnt mit", "commence par"}},
        {"colop.ends-with", {"ends with", "заканчивается на", "закінчується на", "endet mit", "se termine par"}},
        {"colop.gt", {">", ">", ">", ">", ">"}},
        {"colop.gte", {">=", ">=", ">=", ">=", ">="}},
        {"colop.lt", {"<", "<", "<", "<", "<"}},
        {"colop.lte", {"<=", "<=", "<=", "<=", "<="}},
        {"colop.non-empty", {"is not empty", "не пусто", "не порожнє", "ist nicht leer", "n'est pas vide"}},
        {"colop.empty", {"is empty", "пусто", "порожнє", "ist leer", "est vide"}}
    }

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If Not Texts.TryGetValue(key, values) Then Return False
        Dim index = Array.IndexOf(Order, lang)
        text = values(If(index < 0 OrElse index >= values.Length, 0, index))
        Return True
    End Function

    Public Function Has(key As String) As Boolean
        Return Texts.ContainsKey(key)
    End Function

    Friend Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        If Not Order.SequenceEqual(SharedPrefs.Languages) Then result.Add("column texts: language order differs from SharedPrefs.Languages")
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
            For i = 0 To Math.Min(pair.Value.Length, Order.Length) - 1
                If String.IsNullOrWhiteSpace(pair.Value(i)) Then result.Add(Order(i) & ": " & pair.Key)
            Next
        Next
        Return result
    End Function

End Module
