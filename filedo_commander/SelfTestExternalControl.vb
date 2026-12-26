Option Strict On
Option Explicit On
Option Infer On

Imports System.Linq
Imports System.Text.RegularExpressions

' SelfTest for the External control words (FILEDO-0788): 100% 5-locale parity, zero raw-key
' fallback, exact placeholder preservation, and a verbatim spot-check of en/ru/uk against
' WINDOW.md 0.25 section 6. FILEDO-0793's W4 reader reuses VerifyTable: it parses the contract
' tables itself and passes one language map at a time; a non-empty return lists the mismatches.
Friend Module SelfTestExternalControl

    Private ReadOnly Langs As String() = {"en", "ru", "uk", "de", "fr"}

    ' Verbatim WINDOW.md 0.25 section 6 rows (en/ru/uk), embedded so a rewording fails the check.
    Private Function SpotRows() As List(Of Tuple(Of String, String, String))
        Return New List(Of Tuple(Of String, String, String)) From {
            Tuple.Create("switch", "en", "Listen to commands from my other devices"),
            Tuple.Create("switch", "ru", "Принимать команды с моих других устройств"),
            Tuple.Create("switch", "uk", "Приймати команди з моїх інших пристроїв"),
            Tuple.Create("offline-since", "en", "Offline since {time}"),
            Tuple.Create("offline-since", "ru", "Не в сети с {time}"),
            Tuple.Create("offline-since", "uk", "Не в мережі з {time}"),
            Tuple.Create("prompt-title", "en", "{deviceName} asks {program}"),
            Tuple.Create("prompt-title", "ru", "{deviceName} просит {program}"),
            Tuple.Create("prompt-title", "uk", "{deviceName} просить {program}"),
            Tuple.Create("bulk-always-body", "en", "{who}: these commands will run on this device without asking you: {class names}."),
            Tuple.Create("bulk-always-body", "ru", "{who}: такие команды будут выполняться на этом устройстве без вопроса к вам: {class names}."),
            Tuple.Create("bulk-always-body", "uk", "{who}: такі команди виконуватимуться на цьому пристрої без запитання до вас: {class names}."),
            Tuple.Create("new-devices", "en", "New devices (default)"),
            Tuple.Create("new-devices", "ru", "Новые устройства (по умолчанию)"),
            Tuple.Create("new-devices", "uk", "Нові пристрої (типово)"),
            Tuple.Create("bulk-all-to-all", "en", "Allow everything to all devices"),
            Tuple.Create("bulk-all-to-all", "ru", "Разрешить всё всем устройствам"),
            Tuple.Create("bulk-all-to-all", "uk", "Дозволити все всім пристроям"),
            Tuple.Create("bulk-all-to-all-body", "en", "All listed devices and new devices joining this account will run these commands on this device without asking you: {class names}."),
            Tuple.Create("bulk-all-to-all-body", "ru", "Все устройства из списка и новые устройства этого аккаунта будут выполнять на этом устройстве без вопроса к вам: {class names}."),
            Tuple.Create("bulk-all-to-all-body", "uk", "Усі пристрої зі списку та нові пристрої цього акаунта виконуватимуть на цьому пристрої без запитання до вас: {class names}."),
            Tuple.Create("verb.device-media-control", "en", "Previous, Pause, Next, Stop"),
            Tuple.Create("verb.device-media-control", "ru", "Назад, Пауза, Дальше, Стоп"),
            Tuple.Create("verb.device-media-control", "uk", "Назад, Пауза, Далі, Стоп"),
            Tuple.Create("timeout", "en", "no answer in time"),
            Tuple.Create("timeout", "ru", "нет ответа вовремя"),
            Tuple.Create("timeout", "uk", "немає відповіді вчасно")
        }
    End Function

    ' Reusable by the W4 word-check reader (FILEDO-0793): returns "key:lang" lines for every
    ' expected value the module does not return verbatim.
    Friend Function VerifyTable(expected As IEnumerable(Of Tuple(Of String, String, String))) As List(Of String)
        Dim bad As New List(Of String)()
        For Each row In expected
            Dim actual = ExternalControlTexts.T(row.Item1, row.Item2)
            If Not String.Equals(actual, row.Item3, StringComparison.Ordinal) Then
                bad.Add(row.Item1 & ":" & row.Item2)
            End If
        Next
        Return bad
    End Function

    Private Function Placeholders(text As String) As List(Of String)
        Dim found As New List(Of String)()
        For Each m As Match In Regex.Matches(text, "\{[^{}]+\}")
            If Not found.Contains(m.Value) Then found.Add(m.Value)
        Next
        Return found
    End Function

    Friend Sub Run(scratch As String)
        Dim missing = ExternalControlTexts.Missing()
        SelfTest.Check("extctl:texts-complete", missing.Count = 0, String.Join("; ", missing.Take(5)))
        Dim keys = ExternalControlTexts.Keys.ToList()
        ' FILEDO-0790 adds the section 1 "name" word (152); c1-no-account (0.27) makes 153; 0.26 adds 3 keys (156).
        SelfTest.Check("extctl:key-count", keys.Count = 156, keys.Count & " keys")
        Dim raw As New List(Of String)()
        For Each k In keys
            For Each lang In Langs
                Dim t = ExternalControlTexts.T(k, lang)
                ' Some English words equal their key ("done", "busy"), so only another language shows a fallback that way.
                If String.IsNullOrWhiteSpace(t) OrElse (t = k AndAlso lang <> "en") Then raw.Add(k & ":" & lang)
            Next
        Next
        SelfTest.Check("extctl:no-raw-fallback", raw.Count = 0, String.Join(",", raw.Take(5)))
        Dim phBad As New List(Of String)()
        For Each k In keys
            Dim enSet = Placeholders(ExternalControlTexts.T(k, "en"))
            For Each lang In Langs
                Dim got = Placeholders(ExternalControlTexts.T(k, lang))
                If Not enSet.SequenceEqual(got) Then phBad.Add(k & ":" & lang)
            Next
        Next
        SelfTest.Check("extctl:placeholders-preserved", phBad.Count = 0, String.Join(",", phBad.Take(5)))
        Dim spotBad = VerifyTable(SpotRows())
        SelfTest.Check("extctl:verbatim-spot", spotBad.Count = 0, String.Join(",", spotBad.Take(5)))
    End Sub

End Module
