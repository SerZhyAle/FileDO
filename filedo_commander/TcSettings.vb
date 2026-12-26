Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports System.Text

' Taking over from Total Commander (FILEDO-0406), the reading half: finds Total Commander's main
' settings file by itself (or is pointed at it), reads it and the files its sections are redirected to,
' and only reads - nothing in the Total Commander folder is ever written. What it reads: hotlist
' entries, folder tabs, keys, colours, colour rules, font, selection masks and new-folder names.
' Private names (hotlist titles, paths) live only in memory and on screen; nothing here logs them.

' One ini file: sections in file order, each a list of key=value lines (a key may repeat across
' sections of the same name; the later line wins on lookup, as Total Commander does).
Public NotInheritable Class TcIni
    Private ReadOnly _sections As New Dictionary(Of String, List(Of KeyValuePair(Of String, String)))(StringComparer.OrdinalIgnoreCase)
    Public ReadOnly Property Path As String

    Private Sub New(path As String)
        Me.Path = path
    End Sub

    ' Reads a file in UTF-16 (with its byte order mark), UTF-8 or the ANSI fallback. Nothing on failure,
    ' with a plain reason in problem; unreadable names the failure when the file could not be read at all,
    ' so a localized caller does not have to embed the English reason.
    Public Shared Function Load(path As String, ByRef problem As String, Optional ByRef unreadable As String = Nothing) As TcIni
        problem = Nothing
        unreadable = Nothing
        Dim bytes As Byte()
        Try
            bytes = File.ReadAllBytes(path)
        Catch ex As Exception
            unreadable = ex.GetType().Name
            problem = String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.ini.unreadable"), unreadable)
            Return Nothing
        End Try
        Return Parse(Decode(bytes), path, problem)
    End Function

    Public Shared Function Decode(bytes As Byte()) As String
        If bytes.Length >= 2 AndAlso bytes(0) = &HFF AndAlso bytes(1) = &HFE Then Return Encoding.Unicode.GetString(bytes, 2, bytes.Length - 2)
        If bytes.Length >= 2 AndAlso bytes(0) = &HFE AndAlso bytes(1) = &HFF Then Return Encoding.BigEndianUnicode.GetString(bytes, 2, bytes.Length - 2)
        If bytes.Length >= 3 AndAlso bytes(0) = &HEF AndAlso bytes(1) = &HBB AndAlso bytes(2) = &HBF Then Return Encoding.UTF8.GetString(bytes, 3, bytes.Length - 3)
        Try
            Return New UTF8Encoding(False, True).GetString(bytes)
        Catch ex As DecoderFallbackException
            Return AnsiEncoding().GetString(bytes)
        End Try
    End Function

    ' The system ANSI code page (for example Windows-1251 on a Cyrillic system): what Total Commander
    ' writes into an ini file that has no byte-order mark and is not UTF-8. Latin-1 only when the
    ' code page cannot be opened.
    Public Shared Function AnsiEncoding() As Encoding
        If System.Threading.Interlocked.Exchange(_providerRegistered, 1) = 0 Then Encoding.RegisterProvider(CodePagesEncodingProvider.Instance)
        Try
            Return Encoding.GetEncoding(GetACP())
        Catch ex As ArgumentException
            Return Encoding.Latin1
        End Try
    End Function

    Private Shared _providerRegistered As Integer

    <System.Runtime.InteropServices.DllImport("kernel32.dll")>
    Private Shared Function GetACP() As Integer
    End Function

    ' A text with no section header and no key line, or with control characters other than line ends
    ' and tabs, is not an ini file.
    Public Shared Function Parse(text As String, path As String, ByRef problem As String) As TcIni
        problem = Nothing
        Dim ini As New TcIni(path)
        Dim current As List(Of KeyValuePair(Of String, String)) = Nothing
        Dim recognised = 0
        For Each raw In text.Split({vbCrLf, vbLf, vbCr}, StringSplitOptions.None)
            Dim line = raw.Trim()
            If line.Length = 0 OrElse line.StartsWith(";", StringComparison.Ordinal) Then Continue For
            If line.Any(Function(ch) Char.IsControl(ch) AndAlso ch <> ChrW(9)) Then
                problem = CommanderText.T("tc.ini.notSettings")
                Return Nothing
            End If
            If line.StartsWith("[", StringComparison.Ordinal) AndAlso line.EndsWith("]", StringComparison.Ordinal) Then
                Dim name = line.Substring(1, line.Length - 2)
                If Not ini._sections.TryGetValue(name, current) Then
                    current = New List(Of KeyValuePair(Of String, String))()
                    ini._sections(name) = current
                End If
                recognised += 1
                Continue For
            End If
            Dim eq = line.IndexOf("="c)
            If eq <= 0 OrElse current Is Nothing Then Continue For
            current.Add(New KeyValuePair(Of String, String)(line.Substring(0, eq).Trim(), line.Substring(eq + 1)))
            recognised += 1
        Next
        If recognised = 0 Then
            problem = CommanderText.T("tc.ini.notSettings")
            Return Nothing
        End If
        Return ini
    End Function

    Public Function HasSection(name As String) As Boolean
        Return _sections.ContainsKey(name)
    End Function

    Public Function Lines(section As String) As List(Of KeyValuePair(Of String, String))
        Dim l As List(Of KeyValuePair(Of String, String)) = Nothing
        Return If(_sections.TryGetValue(section, l), l, New List(Of KeyValuePair(Of String, String))())
    End Function

    Public Function Value(section As String, key As String) As String
        Dim result As String = Nothing
        For Each p In Lines(section)
            If String.Equals(p.Key, key, StringComparison.OrdinalIgnoreCase) Then result = p.Value
        Next
        Return result
    End Function

    Public ReadOnly Property SectionNames As IEnumerable(Of String)
        Get
            Return _sections.Keys
        End Get
    End Property
End Class

' Where Total Commander keeps its main settings file.
Public NotInheritable Class TcFolder

    Public Const MainFileName As String = "wincmd.ini"

    ' The main settings file from a folder or a file path the user pointed at, or Nothing.
    Public Shared Function MainFileIn(pointed As String) As String
        If String.IsNullOrWhiteSpace(pointed) Then Return Nothing
        If File.Exists(pointed) Then Return pointed
        If Not Directory.Exists(pointed) Then Return Nothing
        Dim candidate = Path.Combine(pointed, MainFileName)
        Return If(File.Exists(candidate), candidate, Nothing)
    End Function

    ' Finds the main settings file by itself: the COMMANDER_INI variable, a running Total Commander's
    ' folder, the registry's IniFileName and InstallDir, then the per-user folder. Nothing when none.
    Public Shared Function Find() As String
        Dim tries As New List(Of String)()
        tries.Add(Environment.GetEnvironmentVariable("COMMANDER_INI"))
        tries.Add(Environment.GetEnvironmentVariable("COMMANDER_PATH"))
        Try
            For Each name In {"TOTALCMD64", "TOTALCMD"}
                For Each p In Diagnostics.Process.GetProcessesByName(name)
                    Try
                        tries.Add(Path.GetDirectoryName(p.MainModule.FileName))
                    Catch
                    End Try
                Next
            Next
        Catch
        End Try
        Try
            Using key = Microsoft.Win32.Registry.CurrentUser.OpenSubKey("Software\Ghisler\Total Commander")
                If key IsNot Nothing Then
                    tries.Add(Environment.ExpandEnvironmentVariables(If(TryCast(key.GetValue("IniFileName"), String), "")))
                    tries.Add(TryCast(key.GetValue("InstallDir"), String))
                End If
            End Using
        Catch
        End Try
        tries.Add(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "GHISLER"))
        For Each candidate In tries
            Dim found = MainFileIn(candidate)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function

    ' Test seam for finding Total Commander's executable (FILEDO-1537).
    Friend Shared Property FindExecutableOverride As Func(Of String, String)

    ' Total Commander's executable in a folder or pointed file path, or Nothing.
    Public Shared Function ExecutableIn(pointed As String) As String
        If String.IsNullOrWhiteSpace(pointed) Then Return Nothing
        Dim folder As String
        If File.Exists(pointed) Then
            Dim name = Path.GetFileName(pointed)
            If String.Equals(name, "TOTALCMD64.EXE", StringComparison.OrdinalIgnoreCase) OrElse
               String.Equals(name, "TOTALCMD.EXE", StringComparison.OrdinalIgnoreCase) Then
                Return pointed
            End If
            folder = Path.GetDirectoryName(pointed)
        Else
            folder = pointed
        End If
        If String.IsNullOrWhiteSpace(folder) OrElse Not Directory.Exists(folder) Then Return Nothing
        For Each exeName In {"TOTALCMD64.EXE", "TOTALCMD.EXE"}
            Dim candidate = Path.Combine(folder, exeName)
            If File.Exists(candidate) Then Return candidate
        Next
        Return Nothing
    End Function

    ' Finds Total Commander's executable (read-only): pointed path, COMMANDER_EXE / COMMANDER_PATH,
    ' a running Total Commander process, then registry InstallDir / IniFileName. Nothing when not found.
    Public Shared Function FindExecutable(Optional pointed As String = Nothing) As String
        If FindExecutableOverride IsNot Nothing Then Return FindExecutableOverride.Invoke(pointed)
        Dim tries As New List(Of String)()
        If Not String.IsNullOrWhiteSpace(pointed) Then tries.Add(pointed)
        tries.Add(Environment.GetEnvironmentVariable("COMMANDER_EXE"))
        tries.Add(Environment.GetEnvironmentVariable("COMMANDER_PATH"))
        Try
            For Each name In {"TOTALCMD64", "TOTALCMD"}
                For Each p In Diagnostics.Process.GetProcessesByName(name)
                    Try
                        tries.Add(p.MainModule.FileName)
                    Catch
                    End Try
                Next
            Next
        Catch
        End Try
        For Each hive In {Microsoft.Win32.Registry.CurrentUser, Microsoft.Win32.Registry.LocalMachine}
            For Each subKey In {"Software\Ghisler\Total Commander", "Software\WOW6432Node\Ghisler\Total Commander"}
                If hive Is Microsoft.Win32.Registry.CurrentUser AndAlso subKey.Contains("WOW6432Node", StringComparison.Ordinal) Then Continue For
                Try
                    Using key = hive.OpenSubKey(subKey)
                        If key IsNot Nothing Then
                            tries.Add(TryCast(key.GetValue("InstallDir"), String))
                            If hive Is Microsoft.Win32.Registry.CurrentUser Then
                                tries.Add(Environment.ExpandEnvironmentVariables(If(TryCast(key.GetValue("IniFileName"), String), "")))
                            End If
                        End If
                    End Using
                Catch
                End Try
            Next
        Next
        For Each candidate In tries
            Dim found = ExecutableIn(candidate)
            If found IsNot Nothing Then Return found
        Next
        Return Nothing
    End Function
End Class

Public Enum TcKeyVerdict
    ' Works at once (its action ships in M1).
    Taken = 0
    ' Kept, works when its milestone ships.
    Held = 1
    ' A Windows-key chord: offered, off until the user turns it on.
    OfferedOff = 2
    ' Not taken; Reason says why.
    Dropped = 3
End Enum

' One key line of Total Commander's key settings and what take-over does with it.
Public NotInheritable Class TcKeyRow
    Public Property TcKey As String = ""
    Public Property TcCommand As String = ""
    ' The chord in the shared notation, or Nothing when the key name cannot be mapped.
    Public Property Chord As String
    Public Property ActionId As String
    Public Property Milestone As Integer
    Public Property Verdict As TcKeyVerdict
    ' A plain English reason for a dropped or held row.
    Public Property Reason As String = ""
End Class

' A Total Commander colour rule: the saved search it names and its colour.
Public NotInheritable Class TcColorRule
    Public Property Search As String = ""
    ' The rule names a saved search (">name"); otherwise Search is the mask itself.
    Public Property Saved As Boolean
    ' What the rule matches, resolved from the saved search; NotTaken says why it cannot colour a list.
    Public Property Masks As String
    Public Property Flags As String = ""
    Public Property NotTaken As String
    Public Property NotTakenKey As String
    Public Property Color As System.Windows.Media.Color
End Class

Public Enum TcSkipKind
    Malformed01 = 0
    HiddenSystem = 1
    NoLayoutEquivalent = 2
End Enum

Public NotInheritable Class TcSkippedSetting
    Public Property Kind As TcSkipKind
    Public Property Key As String = ""
    Public Property RawValue As String = ""
End Class

' One column of a Total Commander custom column view that Commander cannot show, and why (FILEDO-1536).
Public NotInheritable Class TcSkippedColumn
    ' The item as the view line wrote it, for example a plugin field; shown on screen only.
    Public Property Source As String = ""
    Public Property ReasonKey As String = ""
End Class

' One Total Commander custom column view: the columns Commander can show (the name column first) and the
' ones it cannot. A view is taken when at least one column besides the name maps.
Public NotInheritable Class TcColumnView
    Public Const IdPrefix As String = "tc-view-"
    Public Property Number As Integer
    Public Property Title As String = ""
    Public ReadOnly Property Columns As New List(Of ColumnSpec)()
    Public ReadOnly Property Skipped As New List(Of TcSkippedColumn)()
    ' The key Total Commander gives the view, when Commander can give it to the view too.
    Public Property Shortcut As String = ""
    ' The key that was refused (another column view already owns it) and the reason key.
    Public Property RefusedChord As String = ""
    Public Property RefusedKey As String = ""

    Public ReadOnly Property Id As String
        Get
            Return IdPrefix & Number.ToString(Globalization.CultureInfo.InvariantCulture)
        End Get
    End Property

    Public ReadOnly Property Taken As Boolean
        Get
            Return Columns.Count > 1
        End Get
    End Property
End Class

Public Enum TcAssociationVerdict
    ' A Commander action does the same (the internal viewer or editor).
    Mapped = 0
    ' FileDO already opens this kind itself (the Windows default program).
    OwnHandling = 1
    ' Not taken; ReasonKey says why.
    Skipped = 2
End Enum

' One file-kind action of Total Commander's [Associations]: the kind and what its open action does.
Public NotInheritable Class TcAssociation
    Public Property Filter As String = ""
    Public Property Command As String = ""
    Public Property Verdict As TcAssociationVerdict
    Public Property ActionId As String
    Public Property ReasonKey As String
End Class

' Everything read from one Total Commander folder.
Public NotInheritable Class TcSettings
    Public Property MainFile As String = ""
    Public ReadOnly Property Hotlist As New Hotlist()
    Public ReadOnly Property LeftTabs As New List(Of String)()
    Public ReadOnly Property RightTabs As New List(Of String)()
    Public Property LeftActiveTab As Integer
    Public Property RightActiveTab As Integer
    Public ReadOnly Property Keys As New List(Of TcKeyRow)()
    ' Colour roles read (background, text, cursor, cursor text, mark, alternate); a missing role keeps the
    ' base scheme's.
    Public ReadOnly Property Colors As New Dictionary(Of String, System.Windows.Media.Color)(StringComparer.Ordinal)
    Public ReadOnly Property ColorRules As New List(Of TcColorRule)()
    Public Property ColorRulesOn As Boolean = True
    Public Property FontName As String
    Public Property FontSize As Double
    Public Property FontBold As Boolean
    Public ReadOnly Property SelectionMasks As New List(Of String)()
    Public ReadOnly Property NewFolderNames As New List(Of String)()
    Public Property OpenClicks As String
    Public Property SpaceMovesDown As Boolean?
    Public Property YearDigits As String
    Public Property RightButtonSelects As Boolean?
    Public Property ShowCommandLine As Boolean?
    Public Property ShowStatus As Boolean?
    Public Property ShowFKeys As Boolean?
    Public Property ShowTabs As Boolean?
    Public Property ShowHeader As Boolean?
    Public Property ShowPath As Boolean?
    Public ReadOnly Property SkippedConfig As New List(Of String)()
    Public ReadOnly Property SkippedConfigItems As New List(Of TcSkippedSetting)()
    ' FILEDO-1536: the custom column views and the file-kind actions.
    Public ReadOnly Property ColumnViews As New List(Of TcColumnView)()
    Public ReadOnly Property Associations As New List(Of TcAssociation)()

    Public ReadOnly Property ColumnViewsTaken As Integer
        Get
            Return ColumnViews.Where(Function(v) v.Taken).Count()
        End Get
    End Property

    ' Columns besides the name column that map, over the views that are taken.
    Public ReadOnly Property ColumnsMapped As Integer
        Get
            Return ColumnViews.Where(Function(v) v.Taken).Sum(Function(v) v.Columns.Count - 1)
        End Get
    End Property

    Public ReadOnly Property ColumnsSkipped As Integer
        Get
            Return ColumnViews.Sum(Function(v) v.Skipped.Count)
        End Get
    End Property

    Public Function AssociationCount(verdict As TcAssociationVerdict) As Integer
        Return Associations.Where(Function(a) a.Verdict = verdict).Count()
    End Function

    ' The tab and title colour roles read (FILEDO-1526 roles, shown in the preview by FILEDO-1536).
    Public ReadOnly Property TabTitleColourCount As Integer
        Get
            Return Colors.Keys.Where(Function(k) k.StartsWith("tab.", StringComparison.Ordinal) OrElse k.StartsWith("title.", StringComparison.Ordinal)).Count()
        End Get
    End Property
    ' Sections that were missing or whose redirected file could not be read, with the reason.
    Public ReadOnly Property NotRead As New List(Of String)()

    Friend Sub AddSkipped(kind As TcSkipKind, key As String, Optional rawValue As String = "", Optional summary As String = "")
        SkippedConfigItems.Add(New TcSkippedSetting() With {.Kind = kind, .Key = key, .RawValue = rawValue})
        If Not String.IsNullOrEmpty(summary) Then SkippedConfig.Add(summary)
    End Sub

    Public ReadOnly Property ProposedSettingsCount As Integer
        Get
            Dim n = 0
            If OpenClicks IsNot Nothing Then n += 1
            If SpaceMovesDown.HasValue Then n += 1
            If YearDigits IsNot Nothing Then n += 1
            If RightButtonSelects.HasValue Then n += 1
            If ShowCommandLine.HasValue Then n += 1
            If ShowStatus.HasValue Then n += 1
            If ShowFKeys.HasValue Then n += 1
            If ShowTabs.HasValue Then n += 1
            If ShowHeader.HasValue Then n += 1
            If ShowPath.HasValue Then n += 1
            Return n
        End Get
    End Property

    Public Function Count(verdict As TcKeyVerdict) As Integer
        Return Keys.Where(Function(k) k.Verdict = verdict).Count()
    End Function

    Public ReadOnly Property HotlistEntries As Integer
        Get
            Return Hotlist.Lines.Where(Function(l) l.Kind = HotlistKind.Entry).Count()
        End Get
    End Property
End Class

Public NotInheritable Class TcReader

    ' Reads the main file and the files its sections are redirected to. Nothing, with a plain reason in
    ' problem, when the main file cannot be read or is not Total Commander's.
    Public Shared Function Read(mainFile As String, registry As ActionRegistry, ByRef problem As String) As TcSettings
        problem = Nothing
        Dim unreadable As String = Nothing
        Dim main = TcIni.Load(mainFile, problem, unreadable)
        If main Is Nothing Then
            problem = If(unreadable Is Nothing, CommanderText.T("tc.bars.notSettingsFile"),
                         String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.settingsUnreadable"), unreadable))
            Return Nothing
        End If
        If Not (main.HasSection("Configuration") OrElse main.HasSection("Shortcuts") OrElse main.HasSection("left") OrElse main.HasSection("DirMenu")) Then
            problem = CommanderText.T("tc.bars.notSettingsFile")
            Return Nothing
        End If
        Dim s As New TcSettings() With {.MainFile = mainFile}
        Dim folder = Path.GetDirectoryName(Path.GetFullPath(mainFile))
        Dim sect = Function(name As String) Section(main, name, folder, s)

        ReadHotlist(sect("DirMenu"), s)
        ReadTabs(sect("lefttabs"), main.Value("left", "path"), s.LeftTabs, Sub(i) s.LeftActiveTab = i)
        ReadTabs(sect("righttabs"), main.Value("right", "path"), s.RightTabs, Sub(i) s.RightActiveTab = i)
        s.Keys.AddRange(TcKeys.Sort(sect("Shortcuts"), False, registry))
        s.Keys.AddRange(TcKeys.Sort(sect("ShortcutsWin"), True, registry))
        Dim dark = main.Value("Configuration", "DarkMode") = "1"
        Dim colours = sect(If(dark, "ColorsDark", "Colors"))
        If colours.Count = 0 Then colours = sect("Colors")
        ReadColours(colours, s)
        ReadFont(main, s)
        Dim searches = sect("searches")
        Dim search = Function(key As String) searches.LastOrDefault(Function(p) String.Equals(p.Key, key, StringComparison.OrdinalIgnoreCase)).Value
        For Each r In s.ColorRules
            If r.Saved Then
                r.Masks = search(r.Search & "_SearchFor")
                r.Flags = If(search(r.Search & "_SearchFlags"), "")
            End If
            If r.Masks Is Nothing Then
                r.NotTakenKey = "tc.colorRule.searchNotFound"
            ElseIf r.Saved AndAlso Not String.IsNullOrEmpty(search(r.Search & "_SearchText")) Then
                r.NotTakenKey = "tc.colorRule.searchesFiles"
            ElseIf r.Saved AndAlso Not String.IsNullOrEmpty(search(r.Search & "_plugin")) Then
                r.NotTakenKey = "tc.colorRule.needsPlugin"
            Else
                r.NotTakenKey = TcColorRules.ProblemKey(r.Masks, r.Flags)
            End If
            If r.NotTakenKey IsNot Nothing Then r.NotTaken = CommanderText.T(r.NotTakenKey)
        Next
        For Each p In sect("Selection")
            ' A selection can name a saved search too: its masks are what is offered.
            Dim mask = If(p.Value.StartsWith(">", StringComparison.Ordinal), search(p.Value.Substring(1).Trim() & "_SearchFor"), p.Value)
            If Not String.IsNullOrWhiteSpace(mask) Then s.SelectionMasks.Add(mask)
        Next
        For Each p In sect("MkDirHistory")
            If p.Value.Length > 0 Then s.NewFolderNames.Add(p.Value)
        Next
        ReadConfigScalars(sect("Configuration"), s)
        ReadLayoutFlags(sect("Layout"), s)
        ReadColumnViews(sect("CustomFields"), s)
        ReadAssociations(sect("Associations"), s)
        Return s
    End Function

    Private Const MaxColumnViews As Integer = 32
    Private Const MaxAssociations As Integer = 400

    ' The Total Commander column fields (tc.<name>) Commander has a column for; a unit or format after the
    ' name (tc.size.bytes, tc.writedate.yMD) is ignored, as Commander picks its own.
    Private Shared ReadOnly TcFields As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"name", StandardColumnProvider.NameField}, {"extension", StandardColumnProvider.ExtField},
        {"size", StandardColumnProvider.SizeField},
        {"writedate", StandardColumnProvider.ModifiedField}, {"writetime", StandardColumnProvider.ModifiedField},
        {"writedatetime", StandardColumnProvider.ModifiedField},
        {"creationdate", "filedo.created"}, {"creationtime", "filedo.created"}, {"creationdatetime", "filedo.created"},
        {"accessdate", "filedo.accessed"}, {"accesstime", "filedo.accessed"}, {"accessdatetime", "filedo.accessed"},
        {"comment", "filedo.comment"}
    }

    Private Shared ReadOnly FieldToken As New System.Text.RegularExpressions.Regex("\[=([^\]]*)\]", System.Text.RegularExpressions.RegexOptions.Compiled)
    Private Shared ReadOnly ViewKeyCommand As New System.Text.RegularExpressions.Regex("^cm_SrcCustomView(\d+)$",
        System.Text.RegularExpressions.RegexOptions.IgnoreCase Or System.Text.RegularExpressions.RegexOptions.Compiled)
    Private Shared ReadOnly FilterKey As New System.Text.RegularExpressions.Regex("^Filter\d+$",
        System.Text.RegularExpressions.RegexOptions.IgnoreCase Or System.Text.RegularExpressions.RegexOptions.Compiled)

    ' Maps one item of a view's Contents line to a Commander column field, or says why it cannot be taken.
    Private Shared Function MapColumn(item As String, ByRef fieldId As String, ByRef reasonKey As String) As Boolean
        fieldId = Nothing
        reasonKey = Nothing
        Dim found = FieldToken.Matches(item)
        If found.Count = 0 Then
            reasonKey = "tc.column.notField"
            Return False
        End If
        If found.Count > 1 OrElse FieldToken.Replace(item, "").Trim().Length > 0 Then
            reasonKey = "tc.column.combined"
            Return False
        End If
        Dim token = found(0).Groups(1).Value.Trim()
        Dim colon = token.IndexOf(":"c)
        If colon >= 0 Then token = token.Substring(0, colon)
        Dim parts = token.Split("."c)
        If parts.Length < 2 Then
            reasonKey = "tc.column.noEquivalent"
            Return False
        End If
        If Not String.Equals(parts(0).Trim(), "tc", StringComparison.OrdinalIgnoreCase) Then
            reasonKey = "tc.column.plugin"
            Return False
        End If
        If TcFields.TryGetValue(parts(1).Trim(), fieldId) Then Return True
        reasonKey = "tc.column.noEquivalent"
        Return False
    End Function

    ' Total Commander's Widths line: one width per column, with the name column's width in front. Only a
    ' positive width of a plausible size is kept; any other shape of the line leaves every width to Commander.
    Private Shared Function ParseWidths(raw As String, itemCount As Integer) As Double()
        Dim result = Enumerable.Repeat(Double.NaN, itemCount).ToArray()
        If String.IsNullOrWhiteSpace(raw) Then Return result
        Dim parts = raw.Split(","c)
        Dim offset As Integer
        If parts.Length = itemCount + 1 Then
            offset = 1
        ElseIf parts.Length = itemCount Then
            offset = 0
        Else
            Return result
        End If
        For i = 0 To itemCount - 1
            Dim w As Integer
            If Integer.TryParse(parts(i + offset).Trim(), Globalization.NumberStyles.Integer, Globalization.CultureInfo.InvariantCulture, w) AndAlso w >= 8 AndAlso w <= 4000 Then result(i) = w
        Next
        Return result
    End Function

    ' FILEDO-1536: [CustomFields] holds Titles (the view names, separated by |) and, for view N, ContentsN
    ' (one [=plugin.field] per column, separated by a literal \n), HeadersN and WidthsN. Each view becomes a
    ' Commander column view with the name column first; plugin fields and fields Commander has no column for
    ' are listed with the reason. The keys Total Commander gives the views (cm_SrcCustomViewN) follow.
    Private Shared Sub ReadColumnViews(lines As List(Of KeyValuePair(Of String, String)), s As TcSettings)
        If lines.Count = 0 Then Return
        Dim find = Function(k As String) lines.LastOrDefault(Function(p) String.Equals(p.Key, k, StringComparison.OrdinalIgnoreCase)).Value
        Dim inv = Globalization.CultureInfo.InvariantCulture
        Dim separator = New String() {"\n"}
        Dim titles = If(find("Titles"), "").Split("|"c)
        For n = 1 To MaxColumnViews
            Dim number = n.ToString(inv)
            Dim contents = find("Contents" & number)
            If contents Is Nothing Then Continue For
            Dim view As New TcColumnView() With {.Number = n}
            view.Title = If(n <= titles.Length AndAlso titles(n - 1).Trim().Length > 0, titles(n - 1).Trim(), "Total Commander " & number)
            Dim items = contents.Split(separator, StringSplitOptions.None)
            Dim headers = If(find("Headers" & number), "").Split(separator, StringSplitOptions.None)
            Dim widths = ParseWidths(find("Widths" & number), items.Length)
            view.Columns.Add(New ColumnSpec(StandardColumnProvider.NameField, "col.name"))
            For i = 0 To items.Length - 1
                Dim item = items(i).Trim()
                If item.Length = 0 Then Continue For
                Dim fieldId As String = Nothing
                Dim reason As String = Nothing
                If Not MapColumn(item, fieldId, reason) Then
                    view.Skipped.Add(New TcSkippedColumn() With {.Source = item, .ReasonKey = reason})
                    Continue For
                End If
                Dim mapped = fieldId
                If view.Columns.Any(Function(c) String.Equals(c.FieldId, mapped, StringComparison.OrdinalIgnoreCase)) Then Continue For
                Dim header = If(i < headers.Length, headers(i).Trim(), "")
                Dim align = If(String.Equals(mapped, StandardColumnProvider.SizeField, StringComparison.Ordinal), ColumnAlign.Right, ColumnAlign.Left)
                view.Columns.Add(New ColumnSpec(mapped, "", align, widths(i), header))
            Next
            s.ColumnViews.Add(view)
        Next

        Dim defaults = ColumnViewStore.DefaultViews()
        For Each row In s.Keys
            Dim m = ViewKeyCommand.Match(row.TcCommand)
            If Not m.Success OrElse row.Chord Is Nothing Then Continue For
            If row.Verdict > TcKeyVerdict.Held Then Continue For
            Dim canonical = KeyChord.Canonical(row.Chord)
            If canonical Is Nothing Then Continue For
            Dim number As Integer
            If Not Integer.TryParse(m.Groups(1).Value, Globalization.NumberStyles.Integer, inv, number) Then Continue For
            Dim view = s.ColumnViews.FirstOrDefault(Function(v) v.Number = number)
            If view Is Nothing OrElse Not view.Taken OrElse view.Shortcut.Length > 0 OrElse view.RefusedChord.Length > 0 Then Continue For
            Dim owner = defaults.Any(Function(d) String.Equals(KeyChord.Canonical(d.Shortcut), canonical, StringComparison.OrdinalIgnoreCase)) OrElse
                        s.ColumnViews.Any(Function(v) v IsNot view AndAlso String.Equals(v.Shortcut, canonical, StringComparison.OrdinalIgnoreCase))
            If owner Then
                view.RefusedChord = canonical
                view.RefusedKey = "tc.view.keyTaken"
            Else
                view.Shortcut = canonical
            End If
        Next
    End Sub

    ' FILEDO-1536: [Associations] holds the file-kind actions: FilterN is a mask list (or >savedsearch) and
    ' FilterN_open its open action; an older file may hold a bare extension=command line instead. Each is
    ' sorted into: a Commander action does the same (the internal viewer or editor), FileDO opens that kind
    ' itself (the Windows default), or not taken with the reason (a program of its own, a command Commander
    ' has no action for). Nothing is stored: Commander picks its viewer and editor by program, not by file kind.
    Private Shared Sub ReadAssociations(lines As List(Of KeyValuePair(Of String, String)), s As TcSettings)
        If lines.Count = 0 Then Return
        Dim effective = EffectiveLines(lines)
        Dim values As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase)
        For Each p In effective
            values(p.Key) = p.Value
        Next
        For Each p In effective
            If s.Associations.Count >= MaxAssociations Then Exit For
            Dim filter As String = Nothing
            Dim command As String = Nothing
            If FilterKey.IsMatch(p.Key) Then
                filter = p.Value.Trim()
                values.TryGetValue(p.Key & "_open", command)
            ElseIf p.Key.Length > 0 AndAlso p.Key.IndexOfAny({"_"c, "."c}) < 0 Then
                filter = "*." & p.Key
                command = p.Value
            End If
            If String.IsNullOrWhiteSpace(filter) Then Continue For
            s.Associations.Add(ClassifyAssociation(filter, command))
        Next
    End Sub

    Private Shared Function ClassifyAssociation(filter As String, command As String) As TcAssociation
        Dim a As New TcAssociation() With {.Filter = filter, .Command = If(command, "").Trim()}
        Dim cmd = a.Command
        If cmd.Length = 0 Then
            a.Verdict = TcAssociationVerdict.Skipped
            a.ReasonKey = "tc.assoc.noCommand"
        ElseIf cmd = "*" OrElse cmd = "**" Then
            a.Verdict = TcAssociationVerdict.OwnHandling
        ElseIf cmd.StartsWith("***", StringComparison.Ordinal) OrElse cmd.StartsWith("cm_", StringComparison.OrdinalIgnoreCase) Then
            Dim name = cmd.TrimStart("*"c).Split({" "c, ControlChars.Tab}, StringSplitOptions.RemoveEmptyEntries).FirstOrDefault()
            Dim action = TcKeys.ActionOf(name)
            If action Is Nothing Then
                a.Verdict = TcAssociationVerdict.Skipped
                a.ReasonKey = "tc.assoc.noInternal"
            Else
                a.Verdict = TcAssociationVerdict.Mapped
                a.ActionId = action
            End If
        Else
            a.Verdict = TcAssociationVerdict.Skipped
            a.ReasonKey = "tc.assoc.program"
        End If
        Return a
    End Function

    ' Keeps the final occurrence of each key (case-insensitive) in order, matching TcIni.Value.
    Private Shared Function EffectiveLines(lines As List(Of KeyValuePair(Of String, String))) As List(Of KeyValuePair(Of String, String))
        Dim lastIndex As New Dictionary(Of String, Integer)(StringComparer.OrdinalIgnoreCase)
        For i = 0 To lines.Count - 1
            lastIndex(lines(i).Key) = i
        Next
        Dim result As New List(Of KeyValuePair(Of String, String))(lastIndex.Count)
        For i = 0 To lines.Count - 1
            If lastIndex(lines(i).Key) = i Then result.Add(lines(i))
        Next
        Return result
    End Function

    Private Shared Sub ReadConfigScalars(lines As List(Of KeyValuePair(Of String, String)), s As TcSettings)
        For Each p In EffectiveLines(lines)
            Dim k = p.Key
            Dim v = p.Value.Trim()
            If String.Equals(k, "SingleClickStart", StringComparison.OrdinalIgnoreCase) Then
                If v = "1" Then
                    s.OpenClicks = "single"
                ElseIf v = "0" Then
                    s.OpenClicks = "double"
                Else
                    s.AddSkipped(TcSkipKind.Malformed01, "SingleClickStart", v, $"SingleClickStart={v} (expected 0 or 1)")
                End If
            ElseIf String.Equals(k, "SpaceMovesDown", StringComparison.OrdinalIgnoreCase) Then
                If v = "1" Then
                    s.SpaceMovesDown = True
                ElseIf v = "0" Then
                    s.SpaceMovesDown = False
                Else
                    s.AddSkipped(TcSkipKind.Malformed01, "SpaceMovesDown", v, $"SpaceMovesDown={v} (expected 0 or 1)")
                End If
            ElseIf String.Equals(k, "ShowHiddenSystem", StringComparison.OrdinalIgnoreCase) Then
                ' Explicitly skipped: TC separates hidden and system bits while Commander has one combined switch.
                s.AddSkipped(TcSkipKind.HiddenSystem, "ShowHiddenSystem", "", "ShowHiddenSystem (TC separates hidden and system bits; Commander has one combined switch)")
            ElseIf String.Equals(k, "ShowCentury", StringComparison.OrdinalIgnoreCase) Then
                If v = "1" Then
                    s.YearDigits = "4"
                ElseIf v = "0" Then
                    s.YearDigits = "2"
                Else
                    s.AddSkipped(TcSkipKind.Malformed01, "ShowCentury", v, $"ShowCentury={v} (expected 0 or 1)")
                End If
            ElseIf String.Equals(k, "UseRightButton", StringComparison.OrdinalIgnoreCase) Then
                If v = "1" Then
                    s.RightButtonSelects = True
                ElseIf v = "0" Then
                    s.RightButtonSelects = False
                Else
                    s.AddSkipped(TcSkipKind.Malformed01, "UseRightButton", v, $"UseRightButton={v} (expected 0 or 1)")
                End If
            End If
        Next
    End Sub

    ' FILEDO-0697: the directly equivalent [Layout] visibility flags. Each is a 0/1 boolean mapping to
    ' one Commander layout flag; unknown keys are skipped without inspecting or exposing their raw values.
    Private Shared Sub ReadLayoutFlags(lines As List(Of KeyValuePair(Of String, String)), s As TcSettings)
        For Each p In EffectiveLines(lines)
            Dim k = p.Key
            Dim canonicalKey As String = Nothing
            If String.Equals(k, "CmdLine", StringComparison.OrdinalIgnoreCase) Then
                canonicalKey = "CmdLine"
            ElseIf String.Equals(k, "StatusBar", StringComparison.OrdinalIgnoreCase) Then
                canonicalKey = "StatusBar"
            ElseIf String.Equals(k, "KeyButtons", StringComparison.OrdinalIgnoreCase) Then
                canonicalKey = "KeyButtons"
            ElseIf String.Equals(k, "DirectoryTabs", StringComparison.OrdinalIgnoreCase) Then
                canonicalKey = "DirectoryTabs"
            ElseIf String.Equals(k, "TabHeader", StringComparison.OrdinalIgnoreCase) Then
                canonicalKey = "TabHeader"
            ElseIf String.Equals(k, "CurDir", StringComparison.OrdinalIgnoreCase) Then
                canonicalKey = "CurDir"
            Else
                s.AddSkipped(TcSkipKind.NoLayoutEquivalent, k, "", $"Layout.{k} (no direct Commander layout equivalent)")
                Continue For
            End If
            Dim v = p.Value.Trim()
            Dim flag As Boolean?
            If v = "1" Then
                flag = True
            ElseIf v = "0" Then
                flag = False
            Else
                s.AddSkipped(TcSkipKind.Malformed01, "Layout." & canonicalKey, v, $"Layout.{canonicalKey}={v} (expected 0 or 1)")
                Continue For
            End If
            Select Case canonicalKey
                Case "CmdLine" : s.ShowCommandLine = flag
                Case "StatusBar" : s.ShowStatus = flag
                Case "KeyButtons" : s.ShowFKeys = flag
                Case "DirectoryTabs" : s.ShowTabs = flag
                Case "TabHeader" : s.ShowHeader = flag
                Case "CurDir" : s.ShowPath = flag
            End Select
        Next
    End Sub

    ' A section's lines, following its RedirectSection line to another file (same section name there).
    Friend Shared Function Section(main As TcIni, name As String, folder As String, s As TcSettings) As List(Of KeyValuePair(Of String, String))
        Dim lines = main.Lines(name)
        Dim redirect = main.Value(name, "RedirectSection")
        If String.IsNullOrWhiteSpace(redirect) Then
            Return lines.Where(Function(p) Not String.Equals(p.Key, "RedirectSection", StringComparison.OrdinalIgnoreCase)).ToList()
        End If
        Dim target = ExpandCommanderPath(redirect.Trim(), folder)
        Dim problem As String = Nothing
        Dim other = TcIni.Load(target, problem)
        If other Is Nothing Then
            s.NotRead.Add(String.Format(Globalization.CultureInfo.CurrentCulture, CommanderText.T("tc.bars.notRead.redirect"), name))
            Return New List(Of KeyValuePair(Of String, String))()
        End If
        Return other.Lines(name)
    End Function

    Friend Shared Function ExpandCommanderPath(value As String, folder As String) As String
        Dim i = value.IndexOf("%COMMANDER_PATH%", StringComparison.OrdinalIgnoreCase)
        If i >= 0 Then value = value.Substring(0, i) & folder & value.Substring(i + "%COMMANDER_PATH%".Length)
        value = Environment.ExpandEnvironmentVariables(value)
        Return If(Path.IsPathRooted(value), value, Path.Combine(folder, value))
    End Function

    ' DirMenu: menuN = title ("-" separator, "-name" submenu, "--" submenu end), cmdN = "cd <folder>" or another
    ' command. Only "cd" entries become hotlist entries; an "&" marks the key letter.
    Private Shared Sub ReadHotlist(lines As List(Of KeyValuePair(Of String, String)), s As TcSettings)
        Dim menus As New SortedDictionary(Of Integer, String)()
        Dim cmds As New Dictionary(Of Integer, String)()
        For Each p In lines
            Dim n As Integer
            If p.Key.StartsWith("menu", StringComparison.OrdinalIgnoreCase) AndAlso Integer.TryParse(p.Key.Substring(4), n) Then menus(n) = p.Value
            If p.Key.StartsWith("cmd", StringComparison.OrdinalIgnoreCase) AndAlso Integer.TryParse(p.Key.Substring(3), n) Then cmds(n) = p.Value
        Next
        Dim level = 0
        For Each m In menus
            Dim title = m.Value
            If title = "--" Then
                level = Math.Max(0, level - 1)
                Continue For
            End If
            If title = "-" Then
                s.Hotlist.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.Separator, .Level = level})
                Continue For
            End If
            If title.StartsWith("-", StringComparison.Ordinal) Then
                s.Hotlist.Lines.Add(New HotlistLine() With {.Kind = HotlistKind.SubMenu, .Title = CleanTitle(title.Substring(1)), .Level = level, .FromTc = True})
                level = Math.Min(Hotlist.MaxDepth - 1, level + 1)
                Continue For
            End If
            Dim cmd As String = Nothing
            If Not cmds.TryGetValue(m.Key, cmd) Then Continue For
            cmd = cmd.Trim()
            If Not cmd.StartsWith("cd ", StringComparison.OrdinalIgnoreCase) Then Continue For
            s.Hotlist.Lines.Add(New HotlistLine() With {
                .Kind = HotlistKind.Entry, .FromTc = True, .Title = CleanTitle(title), .Folder = cmd.Substring(3).Trim().Trim(""""c),
                .KeyLetter = KeyLetterOf(title), .Level = level})
        Next
    End Sub

    Private Shared Function CleanTitle(title As String) As String
        Return title.Replace("&&", ChrW(1)).Replace("&", "").Replace(ChrW(1), "&").Trim()
    End Function

    Private Shared Function KeyLetterOf(title As String) As String
        For i = 0 To title.Length - 2
            If title(i) = "&"c Then
                If title(i + 1) = "&"c Then
                    i += 1
                    Continue For
                End If
                Return HotlistLine.CleanKey(title(i + 1).ToString())
            End If
        Next
        Return ""
    End Function

    ' The tab section holds the other tabs; the active tab's folder is the panel section's "path", and
    ' "activetab" says where it sits among them.
    Private Shared Sub ReadTabs(lines As List(Of KeyValuePair(Of String, String)), activePath As String, tabs As List(Of String), setActive As Action(Of Integer))
        Dim paths As New SortedDictionary(Of Integer, String)()
        Dim active = 0
        For Each p In lines
            Dim n As Integer
            If p.Key.EndsWith("_path", StringComparison.OrdinalIgnoreCase) AndAlso
               Integer.TryParse(p.Key.Substring(0, p.Key.Length - 5), n) AndAlso p.Value.Length > 0 Then paths(n) = p.Value
            If String.Equals(p.Key, "activetab", StringComparison.OrdinalIgnoreCase) AndAlso Integer.TryParse(p.Value, n) Then active = n
        Next
        tabs.AddRange(paths.Values)
        If String.IsNullOrWhiteSpace(activePath) Then
            setActive(Math.Max(0, Math.Min(tabs.Count - 1, active)))
            Return
        End If
        active = Math.Max(0, Math.Min(tabs.Count, active))
        tabs.Insert(active, activePath.Trim())
        setActive(active)
    End Sub

    ' Total Commander stores a colour as a decimal number red + green*256 + blue*65536; -1 = its default.
    Friend Shared Function TcColor(value As String, ByRef c As System.Windows.Media.Color) As Boolean
        Dim n As Long
        If value Is Nothing OrElse Not Long.TryParse(value.Trim(), n) OrElse n < 0 OrElse n > &HFFFFFF Then Return False
        c = System.Windows.Media.Color.FromRgb(CByte(n And &HFF), CByte((n >> 8) And &HFF), CByte((n >> 16) And &HFF))
        Return True
    End Function

    Private Shared ReadOnly ColourKeys As String()() = {
        New String() {"BackColor", "surface"}, New String() {"ForeColor", "text"}, New String() {"CursorColor", "cursor.bar"},
        New String() {"CursorText", "cursor.text"}, New String() {"MarkColor", "mark.text"}, New String() {"BackColor2", "alternate"},
        New String() {"ActiveTitle", "title.active.surface"}, New String() {"ActiveTitleText", "title.active.text"},
        New String() {"InactiveTitle", "title.inactive.surface"}, New String() {"InactiveTitleText", "title.inactive.text"},
        New String() {"ActiveTabColor", "tab.active.surface"}}

    Friend Shared Sub ReadColours(lines As List(Of KeyValuePair(Of String, String)), s As TcSettings)
        Dim find = Function(k As String) lines.LastOrDefault(Function(p) String.Equals(p.Key, k, StringComparison.OrdinalIgnoreCase)).Value
        For Each pair In ColourKeys
            Dim c As System.Windows.Media.Color
            If TcColor(find(pair(0)), c) Then s.Colors(pair(1)) = c
        Next
        Dim n = 1
        Do
            Dim search = find("ColorFilter" & n.ToString(Globalization.CultureInfo.InvariantCulture))
            If search Is Nothing Then Exit Do
            Dim c As System.Windows.Media.Color
            If TcColor(find("ColorFilter" & n.ToString(Globalization.CultureInfo.InvariantCulture) & "Color"), c) Then
                Dim saved = search.StartsWith(">", StringComparison.Ordinal)
                Dim text = search.TrimStart(">"c).Trim()
                s.ColorRules.Add(New TcColorRule() With {.Search = text, .Saved = saved, .Color = c, .Masks = If(saved, Nothing, text)})
            End If
            n += 1
        Loop
    End Sub

    ' The font of the file list: [AllResolutions] first, then the first section that names one.
    Private Shared Sub ReadFont(main As TcIni, s As TcSettings)
        For Each name In {"AllResolutions"}.Concat(main.SectionNames)
            Dim font = main.Value(name, "FontName")
            If String.IsNullOrWhiteSpace(font) Then Continue For
            s.FontName = font.Trim()
            Dim size As Double
            If Double.TryParse(main.Value(name, "FontSize"), Globalization.NumberStyles.Float, Globalization.CultureInfo.InvariantCulture, size) Then s.FontSize = size
            Dim weight As Integer
            s.FontBold = Integer.TryParse(main.Value(name, "FontWeight"), weight) AndAlso weight >= 600
            Return
        Next
    End Sub
End Class

' Sorts Total Commander key lines into taken, held, offered-off and dropped (research 07 section 7).
Public NotInheritable Class TcKeys

    ' Total Commander command -> Commander action id and the milestone it waits for when the action is
    ' not in the registry yet. em_ names are the PowerUser build's user commands.
    Private Shared ReadOnly Commands As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"cm_RenameSingleFile", "file.rename"}, {"cm_RenameOnly", "file.rename"}, {"cm_CreateShortcut", "file.shortcut"},
        {"cm_CopyFullNamesToClip", "files.copyNames"}, {"cm_CopyNamesToClip", "files.copyNamesOnly"},
        {"cm_intCompareFilesByContent", "compare.content"}, {"cm_CompareFilesByContent", "compare.content"},
        {"cm_MatchSrc", "panel.matchOther"},
        {"cm_SwitchHidSys", "view.hidden"}, {"cm_SetAttrib", "files.attributes"}, {"cm_editpath", "path.edit"},
        {"cm_ShowOnlySelected", "view.selectedOnly"}, {"cm_PackFiles", "arc.pack"}, {"cm_UnpackFiles", "arc.unpack"},
        {"cm_GoToFirstFile", "nav.first"}, {"cm_GoToFirstEntry", "nav.first"}, {"cm_SwitchToNextTab", "tab.next"},
        {"cm_SwitchToPreviousTab", "tab.prev"}, {"cm_OpenNewTab", "tab.new"}, {"cm_CloseCurrentTab", "tab.close"},
        {"cm_RereadSource", "panel.reread"}, {"cm_FileSync", "sync.folders"}, {"cm_Exit", "app.quit"},
        {"cm_DirMatch", "compare.lists"}, {"cm_MultiRenameFiles", "files.multiRename"},
        {"cm_SearchFor", "find.files"}, {"cm_Copy", "files.copy"}, {"cm_RenMov", "files.move"}, {"cm_MkDir", "folder.new"},
        {"cm_Delete", "files.delete"}, {"cm_List", "file.view"}, {"cm_Edit", "file.edit"}, {"cm_ExecuteDOS", "app.console"},
        {"em_f11", "app.fullScreen"}, {"em_open_explorer", "app.openExplorer"}, {"em_cmd", "app.console"},
        {"em_PS", "app.powershell"}, {"em_unpack", "arc.unpackHere"}, {"em_maxpack", "arc.pack"},
        {"em_poisk", "find.everything"}, {"em_bak", "files.bak"}, {"em_hideonoff", "files.hiddenToggle"},
        {"em_Notepad", "file.notepad"},
        {"em_internet_url", "bar.menu"}, {"em_|", "bar.menu"}, {"em_bar1", "bar.switch"}, {"em_bar2", "bar.switch"},
        {"em_bar3", "bar.switch"}, {"em_bar4", "bar.switch"}, {"em_bar#", "bar.switch"}, {"em_Alternativ.bar", "bar.switch"},
        {"em_f4", "file.editChooser|3"}, {"em_f9", "file.shortcutDesktop|3"}, {"em_TCUPNew", "file.newText"}
    }

    ' The id of a user command's own action: this and its name in usercmd.ini.
    Public Const UserCommandPrefix As String = "user."

    ' Commands never taken, with the reason the preview shows.
    Private Shared ReadOnly Dropped As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"em_unpackUPX", "a script of the Total Commander build, no use seen"},
        {"em_webinst", "a script of the Total Commander build"},
        {"em_tcas", "changes Windows file associations"},
        {"em_repahta", "a page of the Total Commander build"},
        {"em_webdav_repa", "a page of the Total Commander build"},
        {"em_addon_info", "Total Commander add-ons only"},
        {"em_TeraCopy_cope", "the copy accelerator is out of use; FileDO copies"},
        {"em_TeraCopy_move", "the copy accelerator is out of use; FileDO moves"},
        {"em_delete", "FileDO's wipe replaces the old secure-delete tool"}
    }

    Private Shared ReadOnly KeyNames As New Dictionary(Of String, String)(StringComparer.OrdinalIgnoreCase) From {
        {"UP", "Up"}, {"DOWN", "Down"}, {"LEFT", "Left"}, {"RIGHT", "Right"}, {"ENTER", "Enter"}, {"RETURN", "Enter"},
        {"HOME", "Home"}, {"END", "End"}, {"PGUP", "PageUp"}, {"PGDN", "PageDown"}, {"PRIOR", "PageUp"}, {"NEXT", "PageDown"},
        {"INS", "Insert"}, {"DEL", "Delete"}, {"BACK", "Backspace"}, {"TAB", "Tab"}, {"ESC", "Esc"}, {"SPACE", "Space"},
        {"OEM_-", "Minus"}, {"OEM_MINUS", "Minus"}, {"OEM_PLUS", "Equal"}, {"OEM_=", "Equal"}, {"OEM_,", "Comma"}, {"OEM_.", "Period"},
        {"OEM_US`~", "Backquote"}, {"OEM_US\|", "Backslash"}, {"OEM_US[{", "BracketLeft"}, {"OEM_US]}", "BracketRight"},
        {"NUM+", "NumpadAdd"}, {"NUM-", "NumpadSubtract"}, {"NUM*", "NumpadMultiply"}, {"NUM/", "NumpadDivide"}
    }

    ' FILEDO-0436: the Commander action an unparameterized cm_ command maps to, or Nothing (a bar button's command).
    Friend Shared Function ActionOf(command As String, Optional parameters As String = Nothing) As String
        Dim target As String = Nothing
        If command Is Nothing OrElse Not command.StartsWith("cm_", StringComparison.OrdinalIgnoreCase) OrElse
           command.IndexOfAny({" "c, ControlChars.Tab, ControlChars.Cr, ControlChars.Lf}) >= 0 OrElse
           Not String.IsNullOrWhiteSpace(parameters) Then Return Nothing
        If Not Commands.TryGetValue(command, target) Then
            If command.StartsWith("cm_SrcCustomView", StringComparison.OrdinalIgnoreCase) Then Return "view.columns"
            Return Nothing
        End If
        Return target.Split("|"c)(0)
    End Function

    ' "CAS+F" -> "Ctrl+Shift+Alt+F" (Win added for the ShortcutsWin section), or Nothing.
    Public Shared Function ChordText(tcKey As String, win As Boolean) As String
        Dim mods = ""
        Dim trigger = tcKey.Trim()
        Dim plus = trigger.IndexOf("+"c)
        If plus > 0 AndAlso plus < trigger.Length - 1 Then
            Dim prefix = trigger.Substring(0, plus).ToUpperInvariant()
            If prefix.All(Function(ch) "CSA".Contains(ch)) Then
                mods = prefix
                trigger = trigger.Substring(plus + 1)
            End If
        End If
        Dim name As String = Nothing
        If KeyNames.TryGetValue(trigger, name) Then
            trigger = name
        ElseIf trigger.Length = 1 AndAlso Char.IsLetterOrDigit(trigger(0)) Then
            trigger = trigger.ToUpperInvariant()
        ElseIf trigger.Length >= 2 AndAlso (trigger(0) = "F"c OrElse trigger(0) = "f"c) AndAlso trigger.Substring(1).All(AddressOf Char.IsDigit) Then
            trigger = "F" & trigger.Substring(1)
        Else
            Return Nothing
        End If
        Dim sb As New StringBuilder()
        If mods.Contains("C"c) Then sb.Append("Ctrl+")
        If mods.Contains("S"c) Then sb.Append("Shift+")
        If mods.Contains("A"c) Then sb.Append("Alt+")
        If win Then sb.Append("Win+")
        sb.Append(trigger)
        Return sb.ToString()
    End Function

    ' Every key line of one section, sorted.
    Public Shared Function Sort(lines As List(Of KeyValuePair(Of String, String)), win As Boolean, registry As ActionRegistry) As List(Of TcKeyRow)
        Dim rows As New List(Of TcKeyRow)()
        For Each p In lines
            If p.Key.Length = 0 OrElse p.Value.Trim().Length = 0 Then Continue For
            Dim command = p.Value.Trim()
            Dim bare = command
            Dim gt = bare.IndexOf(">"c)
            If gt > 0 Then
                Dim head = bare.Substring(0, gt)
                If Not String.Equals(head, "cm_Exit", StringComparison.OrdinalIgnoreCase) Then bare = head
            End If
            Dim row As New TcKeyRow() With {.TcKey = p.Key, .TcCommand = bare, .Chord = ChordText(p.Key, win)}
            rows.Add(row)
            Dim why As String = Nothing
            If Dropped.TryGetValue(bare, why) Then
                row.Verdict = TcKeyVerdict.Dropped
                row.Reason = why
                Continue For
            End If
            Dim canonical As String = Nothing
            Dim chord As KeyChord = Nothing
            If row.Chord IsNot Nothing AndAlso KeyChord.TryParse(row.Chord, chord) Then canonical = chord.Text
            If win AndAlso row.Chord IsNot Nothing AndAlso row.Chord.EndsWith("Win+W", StringComparison.Ordinal) Then
                row.Verdict = TcKeyVerdict.Dropped
                row.Reason = "Win+W is the Windows widgets key"
                Continue For
            End If
            If canonical IsNot Nothing Then
                Dim refusal = ChordRules.Refusal(chord)
                If refusal = "refuse.windows" OrElse refusal = "refuse.fixed" Then
                    row.Verdict = TcKeyVerdict.Dropped
                    row.Reason = "the key belongs to Windows or to every scheme"
                    Continue For
                End If
                row.Chord = canonical
            End If
            Dim target As String = Nothing
            If Not Commands.TryGetValue(bare, target) Then
                If bare.StartsWith("cm_SrcCustomView", StringComparison.OrdinalIgnoreCase) Then
                    target = "view.columns"
                ElseIf bare.StartsWith("em_", StringComparison.OrdinalIgnoreCase) Then
                    ' Any other user command: its own action once "Take in" has brought it (FILEDO-0437).
                    target = UserCommandPrefix & bare
                Else
                    row.Verdict = TcKeyVerdict.Dropped
                    row.Reason = "Commander has no such command"
                    Continue For
                End If
            End If
            Dim parts = If(target.StartsWith(UserCommandPrefix, StringComparison.Ordinal), {target}, target.Split("|"c))
            row.ActionId = parts(0)
            ' A bar switch: the category bar of its Alt+digit, else the menu of all bars.
            If row.ActionId = "bar.switch" Then
                row.ActionId = If(canonical IsNot Nothing AndAlso canonical.Length = 5 AndAlso canonical.StartsWith("Alt+", StringComparison.Ordinal) AndAlso
                                  "12345".Contains(canonical(4)), "bar.category." & canonical(4), "bar.menu")
            End If
            Dim action = registry.Find(row.ActionId)
            row.Milestone = If(action IsNot Nothing, action.Milestone, Integer.Parse(If(parts.Length > 1, parts(1), "3"), Globalization.CultureInfo.InvariantCulture))
            If win Then
                row.Verdict = TcKeyVerdict.OfferedOff
                row.Reason = "a Windows-key chord: offered, off"
            ElseIf canonical IsNot Nothing AndAlso ((action IsNot Nothing AndAlso Not action.IsHeld) OrElse
                   row.ActionId.StartsWith(UserCommandPrefix, StringComparison.Ordinal)) Then
                row.Verdict = TcKeyVerdict.Taken
            Else
                row.Verdict = TcKeyVerdict.Held
                row.Reason = If(canonical Is Nothing, "waits: the shared key notation cannot name this key yet",
                                "waits for M" & row.Milestone)
            End If
        Next
        Return rows
    End Function
End Class
