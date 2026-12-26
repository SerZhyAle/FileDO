Option Strict On
Option Explicit On
Option Infer On

' File colours by age and by kind (FILEDO-0403). The default rule set, top to bottom, first match wins:
' changed in the last 10 minutes, in the last hour, in the last day (folders too), then the kinds
' pictures, video, audio, books, documents, playlists and archives (files only). Each rule can be
' turned off (setting "colours.rulesOff", ids separated by commas). A rule colours a row only where the
' scheme names a colour for it, so a later rule still applies when the scheme leaves an earlier one
' uncoloured. The kinds are MEDIA-CLASSIFICATION 0.14 (FILEDO-0513): the closed category enum, the
' extension tables of rule 1 with rule 3 matching, and no category or table of this program's own.
Public Enum MediaCategory
    Image
    Video
    Audio
    Book
    Stream
    Container
    Document
    Unknown
End Enum

Public NotInheritable Class FileColorRules

    Public Const OffSetting As String = "colours.rulesOff"

    Public Shared ReadOnly RuleIds As String() = {
        "age.minutes", "age.hour", "age.day",
        "kind.picture", "kind.video", "kind.audio", "kind.book", "kind.document", "kind.stream", "kind.archive"
    }

    ' Rule ids of the kinds this program had before the shared tables; a saved scheme may still name them.
    Public Shared ReadOnly RetiredRuleIds As String() = {"kind.program", "kind.script"}

    Private Shared ReadOnly KindRules As New Dictionary(Of MediaCategory, String) From {
        {MediaCategory.Image, "kind.picture"}, {MediaCategory.Video, "kind.video"}, {MediaCategory.Audio, "kind.audio"},
        {MediaCategory.Book, "kind.book"}, {MediaCategory.Document, "kind.document"}, {MediaCategory.Stream, "kind.stream"},
        {MediaCategory.Container, "kind.archive"}}

    Private Shared ReadOnly Categories As New Dictionary(Of String, MediaCategory)(StringComparer.OrdinalIgnoreCase)
    Private Shared ReadOnly TemporarySuffixes As String() = {".temp_copy", ".download"}

    Shared Sub New()
        AddCategory(MediaCategory.Image, "jpg jpeg png webp gif bmp avif heic heif svg tiff tif ico wmf emf jxl")
        AddCategory(MediaCategory.Video, "mp4 mkv mov webm 3gp flv wmv m4v avi mpg mpeg ts m2ts vob ogv divx m2v mts 3g2 asf")
        ' .m4b is a book only with chapter cues inside the file; by name alone it is audio (rule 2).
        AddCategory(MediaCategory.Audio, "mp3 m4a flac aac ogg wma opus amr awb ac3 ec3 ac4 adts thd mka oga caf alac mia mid midi wav wave m4b")
        AddCategory(MediaCategory.Book, "epub pdf cbz cbr fb2 mobi cb7 cbt azw3")
        AddCategory(MediaCategory.Stream, "m3u m3u8 pls xspf fmsbcast")
        AddCategory(MediaCategory.Container, "fd-sec zip rar 7z tar gz bz2 xz cab arj lzh iso dmg img vhd vdi qcow2 vmdk")
        AddCategory(MediaCategory.Document, "doc docx rtf odt xls xlsx ods ppt pptx odp txt md json xml csv tsv yaml yml toml ini conf html htm")
    End Sub

    Private Shared Sub AddCategory(category As MediaCategory, extensions As String)
        For Each e In extensions.Split(" "c, StringSplitOptions.RemoveEmptyEntries)
            Categories.Add(e, category)
        Next
    End Sub

    ' The category of a file by its name; Nothing for junk, which receives none (rule 5).
    Public Shared Function CategoryOf(name As String) As MediaCategory?
        Dim bare = If(name, "").TrimEnd("."c, " "c)
        Do
            Dim suffix = TemporarySuffixes.FirstOrDefault(Function(s) bare.EndsWith(s, StringComparison.OrdinalIgnoreCase))
            If suffix Is Nothing Then Exit Do
            bare = bare.Substring(0, bare.Length - suffix.Length).TrimEnd("."c, " "c)
        Loop
        If bare.Length = 0 OrElse bare.StartsWith("."c) OrElse
           String.Equals(bare, "Thumbs.db", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(bare, "desktop.ini", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        Dim dot = bare.LastIndexOf("."c)
        If dot < 0 Then Return MediaCategory.Unknown
        Dim ext = bare.Substring(dot + 1)
        If ext.StartsWith("~"c) OrElse String.Equals(ext, "tmp", StringComparison.OrdinalIgnoreCase) OrElse
           String.Equals(ext, "swp", StringComparison.OrdinalIgnoreCase) Then Return Nothing
        Dim category As MediaCategory
        Return If(Categories.TryGetValue(ext, category), category, MediaCategory.Unknown)
    End Function

    ' The extensions of a kind rule, as "jpg jpeg .."; "" for an age rule.
    Public Shared Function ExtensionsOf(ruleId As String) As String
        Return String.Join(" ", Categories.Where(Function(p) KindRules(p.Value) = ruleId).Select(Function(p) p.Key))
    End Function

    ' The kind rule id of a file name, or Nothing.
    Public Shared Function KindOf(name As String) As String
        Dim category = CategoryOf(name)
        Dim id As String = Nothing
        If category Is Nothing Then Return Nothing
        Return If(KindRules.TryGetValue(category.Value, id), id, Nothing)
    End Function

    ' The ordered, editable rule list (FILEDO-1540); the shipped defaults until the settings hold a list.
    Public Property Model As ColourRuleList = ColourRuleList.Defaults()

    ' The owner's Total Commander rules while they apply (FILEDO-0556): they are tried first, and the rules
    ' above colour the rows none of them fits (FILEDO-0464).
    Public Property Own As TcColorRules

    ' True when the window evaluates Total Commander rules inside Model in their edited order (honouring
    ' user toggles, reorder and deletion); False keeps legacy Own?.Match precedence for direct callers.
    Public Property UseTcFromModel As Boolean

    ' Non-blocking column value lookup and registry used by ColumnValueColourCondition predicates (FILEDO-1533).
    Public Property ColumnValueLookup As Func(Of PanelItem, String, ColumnValue)
    Public Property ColumnRegistry As ColumnProviderRegistry

    Public Function RequiredColumnFieldIds(scheme As PanelScheme) As IReadOnlyList(Of String)
        Return Model.RequiredColumnFieldIds(scheme, UseTcFromModel)
    End Function

    Public Function IsOn(id As String) As Boolean
        Dim entry = Model.Find(id)
        Return entry IsNot Nothing AndAlso entry.Enabled
    End Function

    Public Sub SetOn(id As String, value As Boolean)
        Dim entry = Model.Find(id)
        If entry IsNot Nothing Then entry.Enabled = value
    End Sub

    ' Reads the list; with none stored, the old per-rule switches ("colours.rulesOff") and the Total Commander
    ' rules are migrated into one, and a stored list is brought in line with the Total Commander rules.
    Public Shared Function Read(file As SettingsStore.SettingsFile) As FileColorRules
        Dim rules As New FileColorRules()
        Dim list = ColourRuleList.Read(file)
        If list Is Nothing Then
            For Each id In If(file.GetString(OffSetting, ""), "").Split(","c, StringSplitOptions.RemoveEmptyEntries Or StringSplitOptions.TrimEntries)
                rules.SetOn(id, False)
            Next
            list = rules.Model
        Else
            rules.Model = list
        End If
        list.SyncTc(file)
        Return rules
    End Function

    ' Writes the list, and the old switches too, so an earlier build still reads what is off.
    Public Sub Write(file As SettingsStore.SettingsFile)
        file.SetString(OffSetting, String.Join(",", RuleIds.Where(Function(r) Not IsOn(r))))
        Model.Write(file)
    End Sub

    ' The rule that colours this row under this scheme, or Nothing (the row keeps its plain ink).
    Public Function Classify(item As PanelItem, now As DateTime, scheme As PanelScheme,
                             Optional columnLookup As Func(Of PanelItem, String, ColumnValue) = Nothing,
                             Optional registry As ColumnProviderRegistry = Nothing) As String
        If item Is Nothing OrElse item.IsParent OrElse scheme Is Nothing Then Return Nothing
        If Not UseTcFromModel Then
            Dim mine = Own?.Match(item, now)
            If mine IsNot Nothing Then Return mine
        End If
        Using ColumnColourContext.Use(If(columnLookup, ColumnValueLookup), If(registry, ColumnRegistry))
            Return Model.Classify(item, now, scheme, UseTcFromModel)
        End Using
    End Function
End Class

' Panel and command-line fonts (FILEDO-0403): only families with Latin and Cyrillic letters, Ukrainian
' included, are offered; a scheme suggests one, the user's choice wins; sizes follow the Windows text
' size (SystemFonts), so both grow with the Windows scale. No font is shipped: the DOS schemes suggest
' Consolas (a VGA-style outline font with a free licence and the Ukrainian letters is a later choice).
Public Module SchemeFonts

    Public Const ProbeLetters As String = "AZaz" & "АЯая" & "ІіЇїЄєҐґ"
    Private _installed As List(Of FontFamily)
    Private ReadOnly Coverage As New Dictionary(Of String, Boolean)(StringComparer.OrdinalIgnoreCase)

    Public Function HasLatinAndCyrillic(family As FontFamily) As Boolean
        If family Is Nothing Then Return False
        Dim known As Boolean
        If Coverage.TryGetValue(family.Source, known) Then Return known
        Dim ok = False
        For Each face In family.GetTypefaces()
            Dim glyphs As GlyphTypeface = Nothing
            If face.TryGetGlyphTypeface(glyphs) AndAlso ProbeLetters.All(Function(ch) glyphs.CharacterToGlyphMap.ContainsKey(AscW(ch))) Then
                ok = True
                Exit For
            End If
        Next
        Coverage(family.Source) = ok
        Return ok
    End Function

    Private Function Installed() As List(Of FontFamily)
        If _installed Is Nothing Then _installed = Fonts.SystemFontFamilies.ToList()
        Return _installed
    End Function

    ' The installed families a user may choose, by name.
    Public Function Offered() As List(Of String)
        Return Installed().Where(AddressOf HasLatinAndCyrillic).Select(Function(f) f.Source).
            OrderBy(Function(n) n, StringComparer.CurrentCultureIgnoreCase).ToList()
    End Function

    ' The offered families whose narrow and wide letters take the same width.
    Public Function OfferedMono() As List(Of String)
        Return Offered().Where(Function(n) IsMonospaced(New FontFamily(n))).ToList()
    End Function

    Public Function IsMonospaced(family As FontFamily) As Boolean
        Dim glyphs As GlyphTypeface = Nothing
        If family Is Nothing OrElse Not New Typeface(family, FontStyles.Normal, FontWeights.Normal, FontStretches.Normal).TryGetGlyphTypeface(glyphs) Then Return False
        Dim widths = "iWmШ.".Select(Function(ch)
                                       Dim index As UShort = 0
                                       Return If(glyphs.CharacterToGlyphMap.TryGetValue(AscW(ch), index), glyphs.AdvanceWidths(index), -1.0)
                                   End Function).ToList()
        Return widths.All(Function(w) w > 0 AndAlso Math.Abs(w - widths(0)) < 0.001)
    End Function

    ' The first of the names that is installed and covers both scripts, else the fallback.
    Public Function Pick(fallback As FontFamily, ParamArray names As String()) As FontFamily
        For Each name In names
            If String.IsNullOrWhiteSpace(name) Then Continue For
            Dim family = Installed().FirstOrDefault(Function(f) String.Equals(f.Source, name.Trim(), StringComparison.OrdinalIgnoreCase))
            If family IsNot Nothing AndAlso HasLatinAndCyrillic(family) Then Return family
        Next
        Return fallback
    End Function

End Module
