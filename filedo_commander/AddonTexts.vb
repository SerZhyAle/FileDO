Option Strict On
Option Explicit On
Option Infer On

' Five-language messages for FileDO Commander's open add-on host (FILEDO-1528).
' Wired into CommanderText.T and CommanderText.MissingTexts; AddonHost.Texts keeps
' its English templates for existing self-test assertions.
Public NotInheritable Class AddonTexts

    Private Shared ReadOnly Order As String() = {"en", "ru", "uk", "de", "fr"}

    Private Shared ReadOnly Texts As New Dictionary(Of String, String())(StringComparer.Ordinal) From {
        {"addon.timeout", {
            "{0} did not answer within {1} s and was stopped. It starts again on the next request.",
            "{0} не ответил за {1} с и был остановлен. Он запустится снова при следующем запросе.",
            "{0} не відповів за {1} с і був зупинений. Він запуститься знову під час наступного запиту.",
            "{0} hat innerhalb von {1} s nicht geantwortet und wurde beendet. Es startet bei der nächsten Anfrage neu.",
            "{0} n'a pas répondu en {1} s et a été arrêté. Il redémarrera à la prochaine requête."}},
        {"addon.died", {
            "{0} stopped working. It starts again on the next request.",
            "{0} прекратил работу. Он запустится снова при следующем запросе.",
            "{0} припинив роботу. Він запуститься знову під час наступного запиту.",
            "{0} wurde unerwartet beendet. Es startet bei der nächsten Anfrage neu.",
            "{0} s'est arrêté de fonctionner. Il redémarrera à la prochaine requête."}},
        {"addon.start", {
            "{0} could not be started.",
            "Не удалось запустить {0}.",
            "Не вдалося запустити {0}.",
            "{0} konnte nicht gestartet werden.",
            "Impossible de démarrer {0}."}},
        {"addon.version", {
            "{0} speaks another version of the add-on channel.",
            "{0} использует другую версию канала дополнений.",
            "{0} використовує іншу версію каналу доповнень.",
            "{0} verwendet eine andere Version des Erweiterungskanals.",
            "{0} utilise une autre version du canal d'extensions."}},
        {"addon.failed", {
            "{0} could not do this.",
            "{0} не смог выполнить это действие.",
            "{0} не зміг виконати цю дію.",
            "{0} konnte dies nicht ausführen.",
            "{0} n'a pas pu effectuer cette action."}},
        {"addon.stopped", {
            "The add-on stopped working.",
            "Дополнение прекратило работу.",
            "Доповнення припинило роботу.",
            "Die Erweiterung wurde beendet.",
            "L'extension s'est arrêtée."}},
        {"addon.storeBlocked", {
            "Outside executable add-ons are disabled in the Microsoft Store build of FileDO Commander.",
            "Внешние исполняемые дополнения отключены в сборке FileDO Commander из Microsoft Store.",
            "Зовнішні виконувані доповнення вимкнено у збірці FileDO Commander з Microsoft Store.",
            "Externe ausführbare Erweiterungen sind in der Microsoft-Store-Version von FileDO Commander deaktiviert.",
            "Les extensions exécutables externes sont désactivées dans la version Microsoft Store de FileDO Commander."}},
        {"addon.tcDllRefused", {
            "Total Commander binary plugin files (.dll, .wdx, .wlx, .wcx, .wfx) cannot be loaded. Use an out-of-process FileDO Commander add-on instead.",
            "Бинарные плагины Total Commander (.dll, .wdx, .wlx, .wcx, .wfx) не загружаются. Используйте отдельное дополнение FileDO Commander.",
            "Бінарні плагіни Total Commander (.dll, .wdx, .wlx, .wcx, .wfx) не завантажуються. Використовуйте окреме доповнення FileDO Commander.",
            "Binäre Total-Commander-Plugins (.dll, .wdx, .wlx, .wcx, .wfx) werden nicht geladen. Verwenden Sie stattdessen eine externe FileDO-Commander-Erweiterung.",
            "Les plugins binaires Total Commander (.dll, .wdx, .wlx, .wcx, .wfx) ne sont pas chargés. Utilisez plutôt une extension externe FileDO Commander."}},
        {"addon.builtInProtected", {
            "Built-in add-ons cannot be replaced, disabled, or removed.",
            "Встроенные дополнения нельзя заменить, отключить или удалить.",
            "Вбудовані доповнення не можна замінити, вимкнути або видалити.",
            "Integrierte Erweiterungen können nicht ersetzt, deaktiviert oder entfernt werden.",
            "Les extensions intégrées ne peuvent pas être remplacées, désactivées ni supprimées."}},
        {"addon.menu", {
            "Add-ons",
            "Дополнения",
            "Доповнення",
            "Erweiterungen",
            "Extensions"}},
        {"addon.placeReadOnly", {
            "{0} is read-only.",
            "{0} открыто только для чтения.",
            "{0} відкрито лише для читання.",
            "{0} ist schreibgeschützt.",
            "{0} est en lecture seule."}},
        {"addon.viewer.source", {
            "Viewer add-on",
            "Дополнение просмотра",
            "Доповнення перегляду",
            "Ansichts-Erweiterung",
            "Extension d'aperçu"}},
        {"addon.action.done", {
            "{0} finished.",
            "{0}: выполнено.",
            "{0}: виконано.",
            "{0} abgeschlossen.",
            "{0} terminé."}}
    }

    Public Shared Function Lookup(key As String, lang As String, ByRef text As String) As Boolean
        Dim values As String() = Nothing
        If Not Texts.TryGetValue(key, values) Then Return False
        Dim index = Array.IndexOf(Order, lang)
        text = values(If(index < 0 OrElse index >= values.Length, 0, index))
        Return True
    End Function

    Public Shared Function T(key As String, Optional lang As String = Nothing) As String
        Dim value As String = Nothing
        If Lookup(key, If(lang, SharedPrefs.Language()), value) Then Return value
        Return key
    End Function

    Friend Shared Function Missing() As List(Of String)
        Dim result As New List(Of String)()
        If Not Order.SequenceEqual(SharedPrefs.Languages) Then
            result.Add("addon texts: language order differs from SharedPrefs.Languages")
        End If
        For Each pair In Texts
            If pair.Value.Length <> Order.Length Then result.Add(pair.Key & ": " & pair.Value.Length & " values")
            For i = 0 To Math.Min(pair.Value.Length, Order.Length) - 1
                If String.IsNullOrWhiteSpace(pair.Value(i)) Then result.Add(Order(i) & ": " & pair.Key)
            Next
        Next
        Return result
    End Function

End Class
