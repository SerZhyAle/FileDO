' The guide's and the Command page's own captions (SP-0204, FILEDO-0343). What each command does - its
' one line, its three paragraphs (what it does, when to use it, what it changes), its groups, object
' kinds, option labels, tooltips and safety badges - is the command database's (catalog/i18n/<lang>.json,
' read by CommandCatalog), never a key here. The op_* keys of Localization.vb stay for the copy-strategy
' note of the Copy job and for the page's own words the database has no row for.
'
' OperationStrings is one module with one table per language, merged into every language by
' Localization.GetDict like HelpStrings, so the locale parity rows of --selftest cover it. Same rules as
' Localization.vb: "key|value", no "|" in a value, "\n" for a paragraph break, plain "-" and "..", English as
' the fallback.
Friend Module OperationStrings

    Friend Function EnLines() As String()
        Return New String() {
            "opguide_intro|Every operation FileDO knows, in plain words. Click an operation to read what it does, when to use it and what it changes. Choose Use this command to set it up on the Command page.",
            "opguide_search|Search operations (by name or by words in the description):",
            "opguide_search_none|No operation matches the search. Try another word.",
            "opguide_use|Use this command",
            "opguide_example_fmt|Example: {0}",
            "opguide_browse|Browse commands..",
            "opguide_browse_tip|Choose an operation from a list that describes each one.",
            "opguide_picker_title|Choose a command",
            "opguide_picker_intro|Every operation and what it does. Select one and choose Use this command, or double-click it.",
            "opguide_picker_guide|Full descriptions",
            "opguide_filter_object|Object:",
            "opguide_filter_safety|Safety:",
            "opguide_filter_all|All",
            "opguide_filter_container|Container",
            "opguide_works_on_fmt|Works on: {0}",
            "opguide_options|Options",
            "opguide_col_option|Option",
            "opguide_col_values|Values",
            "opguide_col_meaning|Description",
            "opguide_col_objects|Works on",
            "opguide_col_safety|Safety",
            "opguide_not_on_page|This command is set up in its own window or run from the console; the Command page does not build it.",
            "shell_cmd_option_range_fmt|{0}: the value must be {1}.",
            "shell_cmd_option_conflict_fmt|{0} cannot be used together with {1}.",
            "shell_cmd_option_required_fmt|{0} needs a value."
        }
    End Function

    Friend Function RuLines() As String()
        Return New String() {
            "opguide_intro|Все операции, которые знает FileDO, простыми словами. Нажмите на операцию, чтобы прочитать, что она делает, когда её применять и что она меняет. «Использовать команду» настраивает её на странице «Команда».",
            "opguide_search|Поиск операции (по названию или по словам из описания):",
            "opguide_search_none|Подходящих операций нет. Попробуйте другое слово.",
            "opguide_use|Использовать команду",
            "opguide_example_fmt|Пример: {0}",
            "opguide_browse|Обзор команд..",
            "opguide_browse_tip|Выбрать операцию из списка, где каждая описана.",
            "opguide_picker_title|Выбор команды",
            "opguide_picker_intro|Все операции и что каждая делает. Выберите одну и нажмите «Использовать команду» или дважды щёлкните по ней.",
            "opguide_picker_guide|Полные описания",
            "opguide_filter_object|Объект:",
            "opguide_filter_safety|Безопасность:",
            "opguide_filter_all|Все",
            "opguide_filter_container|Контейнер",
            "opguide_works_on_fmt|Работает с: {0}",
            "opguide_options|Параметры",
            "opguide_col_option|Параметр",
            "opguide_col_values|Значения",
            "opguide_col_meaning|Описание",
            "opguide_col_objects|Работает с",
            "opguide_col_safety|Безопасность",
            "opguide_not_on_page|Эта команда настраивается в своём окне или запускается из консоли; страница «Команда» её не собирает.",
            "shell_cmd_option_range_fmt|{0}: значение должно быть {1}.",
            "shell_cmd_option_conflict_fmt|{0} нельзя использовать вместе с {1}.",
            "shell_cmd_option_required_fmt|Для {0} нужно значение."
        }
    End Function

    Friend Function UkLines() As String()
        Return New String() {
            "opguide_intro|Усі операції, які знає FileDO, простими словами. Натисніть на операцію, щоб прочитати, що вона робить, коли її застосовувати і що вона змінює. «Використати команду» налаштовує її на сторінці «Команда».",
            "opguide_search|Пошук операції (за назвою або за словами з опису):",
            "opguide_search_none|Підхожих операцій немає. Спробуйте інше слово.",
            "opguide_use|Використати команду",
            "opguide_example_fmt|Приклад: {0}",
            "opguide_browse|Огляд команд..",
            "opguide_browse_tip|Вибрати операцію зі списку, де кожну описано.",
            "opguide_picker_title|Вибір команди",
            "opguide_picker_intro|Усі операції та що кожна робить. Виберіть одну і натисніть «Використати команду» або двічі клацніть по ній.",
            "opguide_picker_guide|Повні описи",
            "opguide_filter_object|Об'єкт:",
            "opguide_filter_safety|Безпека:",
            "opguide_filter_all|Усі",
            "opguide_filter_container|Контейнер",
            "opguide_works_on_fmt|Працює з: {0}",
            "opguide_options|Параметри",
            "opguide_col_option|Параметр",
            "opguide_col_values|Значення",
            "opguide_col_meaning|Опис",
            "opguide_col_objects|Працює з",
            "opguide_col_safety|Безпека",
            "opguide_not_on_page|Ця команда налаштовується у власному вікні або запускається з консолі; сторінка «Команда» її не збирає.",
            "shell_cmd_option_range_fmt|{0}: значення має бути {1}.",
            "shell_cmd_option_conflict_fmt|{0} не можна використовувати разом із {1}.",
            "shell_cmd_option_required_fmt|Для {0} потрібне значення."
        }
    End Function

    Friend Function DeLines() As String()
        Return New String() {
            "opguide_intro|Alle Vorgänge, die FileDO kennt, in einfachen Worten. Klicken Sie auf einen Vorgang, um zu lesen, was er tut, wann man ihn nutzt und was er ändert. Befehl verwenden richtet ihn auf der Seite Befehl ein.",
            "opguide_search|Vorgang suchen (nach Name oder Wörtern aus der Beschreibung):",
            "opguide_search_none|Kein Vorgang passt zur Suche. Versuchen Sie ein anderes Wort.",
            "opguide_use|Befehl verwenden",
            "opguide_example_fmt|Beispiel: {0}",
            "opguide_browse|Befehle ansehen..",
            "opguide_browse_tip|Einen Vorgang aus einer Liste wählen, die jeden beschreibt.",
            "opguide_picker_title|Befehl wählen",
            "opguide_picker_intro|Alle Vorgänge und was jeder tut. Wählen Sie einen aus und dann Befehl verwenden, oder klicken Sie ihn doppelt an.",
            "opguide_picker_guide|Ausführliche Beschreibungen",
            "opguide_filter_object|Objekt:",
            "opguide_filter_safety|Sicherheit:",
            "opguide_filter_all|Alle",
            "opguide_filter_container|Container",
            "opguide_works_on_fmt|Arbeitet mit: {0}",
            "opguide_options|Optionen",
            "opguide_col_option|Option",
            "opguide_col_values|Werte",
            "opguide_col_meaning|Beschreibung",
            "opguide_col_objects|Arbeitet mit",
            "opguide_col_safety|Sicherheit",
            "opguide_not_on_page|Dieser Befehl wird in einem eigenen Fenster eingerichtet oder in der Konsole ausgeführt; die Seite Befehl baut ihn nicht.",
            "shell_cmd_option_range_fmt|{0}: Der Wert muss {1} sein.",
            "shell_cmd_option_conflict_fmt|{0} kann nicht zusammen mit {1} verwendet werden.",
            "shell_cmd_option_required_fmt|{0} braucht einen Wert."
        }
    End Function

    Friend Function FrLines() As String()
        Return New String() {
            "opguide_intro|Toutes les opérations que FileDO connaît, en mots simples. Cliquez sur une opération pour lire ce qu'elle fait, quand l'utiliser et ce qu'elle change. Utiliser cette commande la prépare sur la page Commande.",
            "opguide_search|Rechercher une opération (par nom ou par mots de la description) :",
            "opguide_search_none|Aucune opération ne correspond. Essayez un autre mot.",
            "opguide_use|Utiliser cette commande",
            "opguide_example_fmt|Exemple : {0}",
            "opguide_browse|Parcourir les commandes..",
            "opguide_browse_tip|Choisir une opération dans une liste qui décrit chacune d'elles.",
            "opguide_picker_title|Choisir une commande",
            "opguide_picker_intro|Toutes les opérations et ce que fait chacune. Sélectionnez-en une puis choisissez Utiliser cette commande, ou double-cliquez dessus.",
            "opguide_picker_guide|Descriptions complètes",
            "opguide_filter_object|Objet :",
            "opguide_filter_safety|Sécurité :",
            "opguide_filter_all|Tout",
            "opguide_filter_container|Conteneur",
            "opguide_works_on_fmt|S'applique à : {0}",
            "opguide_options|Options",
            "opguide_col_option|Option",
            "opguide_col_values|Valeurs",
            "opguide_col_meaning|Description",
            "opguide_col_objects|S'applique à",
            "opguide_col_safety|Sécurité",
            "opguide_not_on_page|Cette commande se configure dans sa propre fenêtre ou s'exécute dans la console ; la page Commande ne la construit pas.",
            "shell_cmd_option_range_fmt|{0} : la valeur doit être {1}.",
            "shell_cmd_option_conflict_fmt|{0} ne peut pas être utilisé avec {1}.",
            "shell_cmd_option_required_fmt|{0} a besoin d'une valeur."
        }
    End Function

End Module
