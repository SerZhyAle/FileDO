Option Strict On
Option Explicit On
Option Infer On

' FILEDO-0715 (M4 P09): Branch view words in FileDO's five languages (SharedPrefs.Languages).
' House style: plain "-" and "..", Russian "ё". {0}.. are filled by String.Format.
Public Module BranchViewTexts

    Public ReadOnly Keys As String() = {
        "branch.label", "branch.scanning", "branch.done", "branch.stopped",
        "branch.truncated", "branch.unreadable", "branch.noFolder", "branch.unsupported",
        "branch.selectedRoot", "branch.exitTip", "branch.stop", "branch.empty"
    }

    Friend ReadOnly Tables As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"en", {
            "Branch", "Branch view: scanning.. {0} file(s)", "Branch view: {0} file(s)", "Branch view stopped: {0} file(s)",
            "Branch view limit reached ({0} files)", "{0} unreadable", "Select a folder to open branch view.", "Branch view is available for local and network folders.",
            "Branch ({0} folders)", "Click or press Ctrl+B to exit branch view.", "Stop", "No files found in branch view."
        }},
        {"ru", {
            "Ветка", "Ветка: сканирование.. файлов: {0}", "Ветка: файлов: {0}", "Сканирование ветки остановлено: файлов: {0}",
            "Достигнут предел ветки ({0} файлов)", "не прочитано: {0}", "Выберите папку, чтобы открыть вид ветки.", "Вид ветки доступен для локальных и сетевых папок.",
            "Ветка (папок: {0})", "Нажмите здесь или Ctrl+B, чтобы выйти из вида ветки.", "Стоп", "В ветке нет файлов."
        }},
        {"uk", {
            "Гілка", "Гілка: сканування.. файлів: {0}", "Гілка: файлів: {0}", "Сканування гілки зупинено: файлів: {0}",
            "Досягнуто межі гілки ({0} файлів)", "не прочитано: {0}", "Виберіть теку, щоб відкрити вигляд гілки.", "Вигляд гілки доступний для локальних і мережевих тек.",
            "Гілка (тек: {0})", "Натисніть тут або Ctrl+B, щоб вийти з вигляду гілки.", "Стоп", "У гілці немає файлів."
        }},
        {"de", {
            "Zweig", "Zweigansicht: suche.. {0} Datei(en)", "Zweigansicht: {0} Datei(en)", "Zweigansicht gestoppt: {0} Datei(en)",
            "Limit der Zweigansicht erreicht ({0} Dateien)", "{0} nicht lesbar", "Ordner wählen, um die Zweigansicht zu öffnen.", "Die Zweigansicht ist für lokale und Netzwerkordner verfügbar.",
            "Zweig ({0} Ordner)", "Klicken oder Strg+B drücken, um die Zweigansicht zu beenden.", "Stopp", "Keine Dateien in der Zweigansicht gefunden."
        }},
        {"fr", {
            "Branche", "Vue branche : analyse.. {0} fichier(s)", "Vue branche : {0} fichier(s)", "Vue branche arrêtée : {0} fichier(s)",
            "Limite de la vue branche atteinte ({0} fichiers)", "{0} illisible(s)", "Sélectionnez un dossier pour ouvrir la vue branche.", "La vue branche est disponible pour les dossiers locaux et réseau.",
            "Branche ({0} dossiers)", "Cliquez ou appuyez sur Ctrl+B pour quitter la vue branche.", "Arrêter", "Aucun fichier trouvé dans la vue branche."
        }}
    }

    Public Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim index = Array.IndexOf(Keys, key)
        If index < 0 Then Return False
        Dim table As String() = Nothing
        If Not Tables.TryGetValue(lang, table) Then table = Tables("en")
        If index >= table.Length Then table = Tables("en")
        text = table(index)
        Return True
    End Function

    Friend Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        For Each lang In SharedPrefs.Languages
            Dim table As String() = Nothing
            If Not Tables.TryGetValue(lang, table) Then
                result.Add(lang & ": no branch view table")
                Continue For
            End If
            If table.Length <> Keys.Length Then result.Add(lang & ": " & table.Length & " branch view values for " & Keys.Length & " keys")
            For i = 0 To Math.Min(table.Length, Keys.Length) - 1
                If String.IsNullOrWhiteSpace(table(i)) Then result.Add(lang & ": " & Keys(i))
            Next
        Next
        Return result
    End Function
End Module
