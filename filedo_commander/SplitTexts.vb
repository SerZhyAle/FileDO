Option Strict On
Option Explicit On
Option Infer On

' The words of "Split file" and "Combine parts" (FILEDO-1073) in FileDO's five languages: en, ru, uk, de, fr.
Public Module SplitTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"split.size", {"Part size", "Размер части", "Розмір частини", "Teilgröße", "Taille d'une partie"}},
        {"split.fat32", {"FAT32 drive (under 4 GB)", "Диск FAT32 (меньше 4 ГБ)", "Диск FAT32 (менше 4 ГБ)", "FAT32-Laufwerk (unter 4 GB)", "Lecteur FAT32 (moins de 4 Go)"}},
        {"split.dvd", {"DVD", "DVD", "DVD", "DVD", "DVD"}},
        {"split.custom", {"Other size", "Другой размер", "Інший розмір", "Andere Größe", "Autre taille"}},
        {"split.badSize", {"Write the size as a number with KB, MB or GB, for example 700 MB.", "Укажите размер числом с KB, MB или GB, например 700 MB.", "Вкажіть розмір числом із KB, MB або GB, наприклад 700 MB.", "Geben Sie die Größe als Zahl mit KB, MB oder GB an, zum Beispiel 700 MB.", "Indiquez la taille par un nombre suivi de KB, MB ou GB, par exemple 700 MB."}},
        {"split.beside", {"Save beside the source", "Сохранить рядом с исходным", "Зберегти поруч із вихідним", "Neben der Quelle speichern", "Enregistrer à côté de la source"}},
        {"split.checksum", {"Add a checksum file", "Добавить файл контрольных сумм", "Додати файл контрольних сум", "Prüfsummendatei hinzufügen", "Ajouter un fichier de sommes"}},
        {"split.start", {"Split", "Разделить", "Розділити", "Teilen", "Découper"}},
        {"split.join", {"Combine", "Объединить", "Об'єднати", "Zusammenfügen", "Assembler"}}
    }

    Friend Function Lookup(key As String, lang As String, ByRef value As String) As Boolean
        Dim row As String() = Nothing
        If key Is Nothing OrElse Not Texts.TryGetValue(key, row) Then Return False
        value = row(Math.Max(0, Array.IndexOf(Order, lang)))
        Return True
    End Function

    Friend Function Missing() As List(Of String)
        Return Texts.Where(Function(p) p.Value.Length <> Order.Length OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) p.Key).ToList()
    End Function

End Module
