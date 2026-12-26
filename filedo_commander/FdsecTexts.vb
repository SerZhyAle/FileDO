Option Strict On
Option Explicit On
Option Infer On

' The words of secret containers in the panels (FILEDO-0446) in FileDO's five languages: en, ru, uk, de, fr.
' CommanderText.T reads them after the archive texts. House style: plain "-" and "..". {0}.. are filled by
' String.Format.
Public Module SecretTexts

    Private ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"sec.wrong", {"Wrong password, or this file is not a FileDO secret container",
                       "Неверный пароль, или этот файл - не секретный контейнер FileDO",
                       "Хибний пароль, або цей файл - не секретний контейнер FileDO",
                       "Falsches Kennwort, oder diese Datei ist kein geheimer FileDO-Container",
                       "Mot de passe incorrect, ou ce fichier n'est pas un conteneur secret FileDO"}},
        {"sec.damaged", {"The container is damaged and cannot be listed", "Контейнер повреждён, его содержимое не прочитать",
                         "Контейнер пошкоджений, його вміст не прочитати", "Der Container ist beschädigt und lässt sich nicht lesen",
                         "Le conteneur est endommagé et illisible"}},
        {"sec.failed", {"The container could not be read: {0}", "Не удалось прочитать контейнер: {0}", "Не вдалося прочитати контейнер: {0}",
                        "Der Container ließ sich nicht lesen: {0}", "Le conteneur n'a pas pu être lu : {0}"}},
        {"sec.closed", {"The container is closed: leave it and open it again with its password",
                        "Контейнер закрыт: выйдите из него и откройте снова с паролем",
                        "Контейнер закрито: вийдіть із нього й відкрийте знову з паролем",
                        "Der Container ist geschlossen: verlassen und mit dem Kennwort neu öffnen",
                        "Le conteneur est fermé : quittez-le et rouvrez-le avec son mot de passe"}},
        {"sec.sealed", {"A secret container is sealed: copy out of it with F5 or look at a file with F3",
                        "Секретный контейнер запечатан: копируйте из него по F5 или смотрите файл по F3",
                        "Секретний контейнер запечатаний: копіюйте з нього через F5 або дивіться файл через F3",
                        "Ein geheimer Container ist versiegelt: mit F5 herauskopieren oder eine Datei mit F3 ansehen",
                        "Un conteneur secret est scellé : copiez-en avec F5 ou affichez un fichier avec F3"}},
        {"sec.toFolder", {"A container unpacks into an ordinary folder only", "Контейнер распаковывается только в обычную папку",
                          "Контейнер розпаковується лише до звичайної теки", "Ein Container wird nur in einen gewöhnlichen Ordner entpackt",
                          "Un conteneur ne se décompresse que dans un dossier ordinaire"}},
        {"sec.noRun", {"A program is not started from a secret container: copy it out with F5 first",
                       "Программа из секретного контейнера не запускается: сначала скопируйте её по F5",
                       "Програма із секретного контейнера не запускається: спершу скопіюйте її через F5",
                       "Ein Programm wird nicht aus einem geheimen Container gestartet: zuerst mit F5 herauskopieren",
                       "Un programme ne se lance pas depuis un conteneur secret : copiez-le d'abord avec F5"}},
        {"sec.noQueue", {"Unpacking a container does not wait in a queue: it started in the background",
                         "Распаковка контейнера не встаёт в очередь: она запущена в фоне",
                         "Розпакування контейнера не стає в чергу: його запущено у фоні",
                         "Das Entpacken eines Containers wartet in keiner Warteschlange: es läuft im Hintergrund",
                         "La décompression d'un conteneur n'attend pas dans une file : elle a démarré en arrière-plan"}},
        {"sec.run.extract", {"Unpacking {0} from the container to {1}", "Распаковка из контейнера: {0} в {1}",
                             "Розпакування з контейнера: {0} до {1}", "Aus dem Container entpacken: {0} nach {1}",
                             "Décompression depuis le conteneur : {0} vers {1}"}},
        {"sec.dlg.newPassword", {"New password for {0}:", "Новый пароль для {0}:", "Новий пароль для {0}:", "Neues Kennwort für {0}:", "Nouveau mot de passe pour {0} :"}},
        {"sec.dlg.again", {"The same password again for {0}:", "Тот же пароль ещё раз для {0}:", "Той самий пароль ще раз для {0}:", "Dasselbe Kennwort noch einmal für {0}:", "Le même mot de passe encore une fois pour {0} :"}},
        {"sec.dlg.protect", {"Protect", "Защитить", "Захистити", "Schützen", "Protéger"}},
        {"sec.mismatch", {"The two passwords differ: nothing was protected", "Пароли не совпали: ничего не защищено", "Паролі не збіглися: нічого не захищено", "Die Kennwörter stimmen nicht überein: nichts wurde geschützt", "Les deux mots de passe diffèrent : rien n'a été protégé"}},
        {"sec.run.secure", {"Protecting {0} with a password", "Защита паролем: {0}", "Захист паролем: {0}", "Mit Kennwort schützen: {0}", "Protection par mot de passe : {0}"}},
        {"sec.secureFailed", {"Not protected: {0}", "Не защищено: {0}", "Не захищено: {0}", "Nicht geschützt: {0}", "Non protégé : {0}"}},
        {"sec.dlg.title", {"Secret container", "Секретный контейнер", "Секретний контейнер", "Geheimer Container", "Conteneur secret"}},
        {"sec.dlg.password", {"Password of {0}:", "Пароль контейнера {0}:", "Пароль контейнера {0}:", "Kennwort von {0}:", "Mot de passe de {0} :"}},
        {"sec.dlg.open", {"Open", "Открыть", "Відкрити", "Öffnen", "Ouvrir"}},
        {"sec.dlg.show", {"Show", "Показать", "Показати", "Anzeigen", "Afficher"}},
        {"sec.dlg.hide", {"Hide", "Скрыть", "Сховати", "Ausblenden", "Masquer"}},
        {"sec.dlg.showPassword", {"Show password", "Показать пароль", "Показати пароль", "Kennwort anzeigen", "Afficher le mot de passe"}},
        {"sec.dlg.hidePassword", {"Hide password", "Скрыть пароль", "Сховати пароль", "Kennwort ausblenden", "Masquer le mot de passe"}}}

    Public Function Lookup(key As String, language As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If key Is Nothing OrElse Not Texts.TryGetValue(key, values) Then Return False
        text = values(Math.Max(0, Array.IndexOf(Order, If(language, "en"))))
        Return True
    End Function

    Public Function Missing() As List(Of String)
        Return Texts.Where(Function(p) p.Value.Length <> Order.Length OrElse p.Value.Any(Function(v) String.IsNullOrWhiteSpace(v))).
            Select(Function(p) p.Key).ToList()
    End Function
End Module
