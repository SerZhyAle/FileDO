Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Text.Json.Nodes

' APP-COMMANDS 0.9 section 13 (items AE and AF): model, strict parser/validator, AF.1 derived
' queueable rule, selection matching against ActionContext / FileColorRules.CategoryOf, and
' cache v3 JSON round-trip for command-level fileAction declarations.
Public Enum DeclaredAcceptsItems
    File = 0
    Files = 1
    Folder = 2
    Tree = 3
    Panel = 4
End Enum

Public Enum DeclaredActionEffect
    Reads = 0
    CreatesBeside = 1
    CreatesIn = 2
    ChangesInPlace = 3
    Moves = 4
    Deletes = 5
    Sends = 6
End Enum

Public Enum DeclaredActionPlacementKind
    None = 0
    File = 1
    Folder = 2
    Selection = 3
    Panel = 4
End Enum

Public NotInheritable Class DeclaredActionAccepts
    Public Property Categories As List(Of MediaCategory) = New List(Of MediaCategory)()
    ' True when the JSON "categories" array was non-empty, even if all names were unrecognized future entries.
    Public Property HasCategoryFilter As Boolean
    Public Property Extensions As List(Of String) = New List(Of String)()
    Public Property Items As DeclaredAcceptsItems = DeclaredAcceptsItems.Files
    ' 0 means unspecified.
    Public Property Min As Integer
    ' 0 means unspecified.
    Public Property Max As Integer
End Class

Public NotInheritable Class DeclaredActionInput
    Public Property OptionName As String = ""
    Public Property Positional As Boolean
    Public Property ListFileOption As String = ""
    Public Property PerItem As Boolean
End Class

Public NotInheritable Class DeclaredActionPlacement
    Public Property Kind As DeclaredActionPlacementKind = DeclaredActionPlacementKind.None
    Public Property Group As String = ""
    Public Property Order As Integer
    Public Property SuggestedKey As String = ""
End Class

Public NotInheritable Class DeclaredFileAction
    Public Const MaxTitleLength As Integer = 40

    ' Command-level fields used by discovery, policy, invocation and AF.1.
    Public Property Verb As String = ""
    Public Property Exe As String = ""
    Public Property Risk As String = ""
    Public Property Forward As String = "always"
    Public Property ColdStart As String = ""
    Public Property Wait As String = "done"
    Public Property TimeoutMs As Integer
    Public Property Interactive As Boolean
    Public Property Target As String = ""
    Public Property IsRealInput As Boolean
    Public Property Audience As String = "user"
    Public Property Summary As String = ""
    Public Property HasJsonArg As Boolean
    Public Property HasResultArg As Boolean

    ' fileAction fields (item AE).
    Public Property Accepts As DeclaredActionAccepts = New DeclaredActionAccepts()
    Public Property Input As DeclaredActionInput = New DeclaredActionInput()
    Public Property Effect As DeclaredActionEffect = DeclaredActionEffect.Reads
    Public Property OutputOption As String = ""
    Public Property OutputKind As String = ""
    Public Property ProgressEvents As Boolean
    Public Property Meaning As String = ""
    Public Property Title As String = ""
    Public Property Placement As DeclaredActionPlacement = New DeclaredActionPlacement()

    ' Strictly parses and validates a command's optional "fileAction" object (APP-COMMANDS 0.9 item AE).
    ' Unknown JSON members are ignored (rule 18), including any declared "queueable" flag (AF.1).
    ' Returns Nothing softly when absent or malformed.
    Public Shared Function ReadFileAction(commandObj As JsonObject, Optional rootExe As String = "") As DeclaredFileAction
        If commandObj Is Nothing Then Return Nothing
        Dim faNode As JsonNode = Nothing
        If Not commandObj.TryGetPropertyValue("fileAction", faNode) Then Return Nothing
        Dim fa = TryCast(faNode, JsonObject)
        If fa Is Nothing Then Return Nothing

        Dim verb = ""
        If Not TryReadNonEmptyString(commandObj, "name", verb) Then Return Nothing

        Dim acceptsNode As JsonNode = Nothing
        If Not fa.TryGetPropertyValue("accepts", acceptsNode) Then Return Nothing
        Dim acceptsObj = TryCast(acceptsNode, JsonObject)
        If acceptsObj Is Nothing Then Return Nothing

        Dim accepts = ParseAccepts(acceptsObj)
        If accepts Is Nothing Then Return Nothing

        Dim input As DeclaredActionInput = Nothing
        If Not TryParseInput(fa, input) Then Return Nothing

        Dim effect = DeclaredActionEffect.Reads
        If Not TryParseEffect(fa, effect) Then Return Nothing

        Dim outputOption = ""
        Dim outputKind = ""
        If Not TryParseOutput(fa, outputOption, outputKind) Then Return Nothing

        Dim progressEvents = False
        If Not TryParseProgress(fa, progressEvents) Then Return Nothing

        Dim meaning = ""
        If Not TryReadOptionalString(fa, "meaning", meaning) Then Return Nothing

        Dim title = ""
        If Not TryReadOptionalString(fa, "title", title) Then Return Nothing
        title = title.Trim()
        If title.Length > MaxTitleLength Then Return Nothing

        Dim placement As DeclaredActionPlacement = Nothing
        If Not TryParsePlacement(fa, placement) Then Return Nothing

        Dim action As New DeclaredFileAction With {
            .Verb = verb.Trim(),
            .Exe = If(rootExe, "").Trim(),
            .Accepts = accepts,
            .Input = input,
            .Effect = effect,
            .OutputOption = outputOption,
            .OutputKind = outputKind,
            .ProgressEvents = progressEvents,
            .Meaning = meaning.Trim(),
            .Title = title,
            .Placement = placement
        }

        Dim cmdExe = ""
        If TryReadOptionalString(commandObj, "exe", cmdExe) AndAlso cmdExe.Trim().Length > 0 Then
            action.Exe = cmdExe.Trim()
        End If
        Dim risk = ""
        If TryReadOptionalString(commandObj, "risk", risk) Then action.Risk = risk.Trim()
        Dim fwd = ""
        If TryReadOptionalString(commandObj, "forward", fwd) AndAlso fwd.Trim().Length > 0 Then
            action.Forward = fwd.Trim()
        End If
        Dim coldStart = ""
        If TryReadOptionalString(commandObj, "coldStart", coldStart) Then action.ColdStart = coldStart.Trim()
        Dim wait = ""
        If TryReadOptionalString(commandObj, "wait", wait) AndAlso wait.Trim().Length > 0 Then
            action.Wait = wait.Trim()
        End If
        Dim timeoutMs = 0
        If TryReadOptionalInt(commandObj, "timeoutMs", timeoutMs) AndAlso timeoutMs > 0 Then
            action.TimeoutMs = timeoutMs
        End If
        Dim interactive = False
        If TryReadOptionalBool(commandObj, "interactive", interactive) Then action.Interactive = interactive
        Dim target = ""
        If TryReadOptionalString(commandObj, "target", target) Then action.Target = target.Trim()
        Dim audience = ""
        If TryReadOptionalString(commandObj, "audience", audience) AndAlso audience.Trim().Length > 0 Then
            action.Audience = audience.Trim()
        End If
        Dim summary = ""
        If TryReadOptionalString(commandObj, "summary", summary) Then action.Summary = summary.Trim()

        Dim hasWindowTargetArg = False
        Dim argsNode As JsonNode = Nothing
        If commandObj.TryGetPropertyValue("args", argsNode) Then
            Dim argsArr = TryCast(argsNode, JsonArray)
            If argsArr IsNot Nothing Then
                For Each el In argsArr
                    Dim argObj = TryCast(el, JsonObject)
                    If argObj Is Nothing Then Continue For
                    Dim argName = ""
                    If Not TryReadNonEmptyString(argObj, "name", argName) Then Continue For
                    argName = argName.Trim()
                    If String.Equals(argName, "json", StringComparison.OrdinalIgnoreCase) Then action.HasJsonArg = True
                    If String.Equals(argName, "result", StringComparison.OrdinalIgnoreCase) Then action.HasResultArg = True
                    If String.Equals(argName, "window-pid", StringComparison.OrdinalIgnoreCase) OrElse
                       String.Equals(argName, "window-title", StringComparison.OrdinalIgnoreCase) Then
                        hasWindowTargetArg = True
                    End If
                Next
            End If
        End If

        Dim explicitRealInput = False
        For Each markerKey In {"realInput", "sendsInput", "real-input"}
            Dim b = False
            If TryReadOptionalBool(commandObj, markerKey, b) AndAlso b Then explicitRealInput = True
        Next
        Dim writesAndForwards = String.Equals(action.Risk, "writes-user-data", StringComparison.OrdinalIgnoreCase) AndAlso
                                Not String.Equals(action.Forward, "never", StringComparison.OrdinalIgnoreCase)
        Dim verbLooksInput = String.Equals(action.Verb, "input", StringComparison.OrdinalIgnoreCase) OrElse
                             action.Verb.StartsWith("input ", StringComparison.OrdinalIgnoreCase)
        Dim refuseWithWindowArgs = String.Equals(action.ColdStart, "refuse", StringComparison.OrdinalIgnoreCase) AndAlso hasWindowTargetArg
        action.IsRealInput = explicitRealInput OrElse (writesAndForwards AndAlso (verbLooksInput OrElse refuseWithWindowArgs))

        Return action
    End Function

    ' APP-COMMANDS 0.9 AF.1: queueable is derived, never declared.
    Public Shared Function DeriveQueueable(action As DeclaredFileAction, programIsRunning As Boolean) As Boolean
        If action Is Nothing Then Return False
        If action.Interactive Then Return False
        If String.Equals(action.Target, "focused-window", StringComparison.OrdinalIgnoreCase) Then Return False
        If action.IsRealInput Then Return False
        If String.Equals(action.ColdStart, "refuse", StringComparison.OrdinalIgnoreCase) AndAlso Not programIsRunning Then
            Return False
        End If
        Return True
    End Function

    ' Evaluates declared accepts rules against ActionContext and FileColorRules.CategoryOf.
    Public Shared Function MatchesSelection(action As DeclaredFileAction, context As ActionContext) As Boolean
        If action Is Nothing OrElse action.Accepts Is Nothing OrElse context Is Nothing Then Return False
        Dim a = action.Accepts
        Dim items = If(context.Items, New List(Of PanelItem)()).Where(Function(i) i IsNot Nothing AndAlso Not i.IsParent).ToList()

        Select Case a.Items
            Case DeclaredAcceptsItems.Panel
                Return Not String.IsNullOrWhiteSpace(context.Folder)
            Case DeclaredAcceptsItems.File
                If items.Count <> 1 OrElse items(0).IsFolder Then Return False
                If a.Min > 1 Then Return False
                If a.Max > 0 AndAlso a.Max < 1 Then Return False
                Return ItemMatchesFileFilter(items(0), a)
            Case DeclaredAcceptsItems.Files
                Dim effMin = If(a.Min > 0, a.Min, 1)
                If items.Count < effMin Then Return False
                If a.Max > 0 AndAlso items.Count > a.Max Then Return False
                Return items.All(Function(i) Not i.IsFolder AndAlso ItemMatchesFileFilter(i, a))
            Case DeclaredAcceptsItems.Folder, DeclaredAcceptsItems.Tree
                Dim effMin = If(a.Min > 0, a.Min, 1)
                Dim effMax = If(a.Max > 0, a.Max, 1)
                If items.Count < effMin OrElse items.Count > effMax Then Return False
                Return items.All(Function(i) i.IsFolder)
            Case Else
                Return False
        End Select
    End Function

    Private Shared Function ItemMatchesFileFilter(item As PanelItem, accepts As DeclaredActionAccepts) As Boolean
        If Not accepts.HasCategoryFilter AndAlso accepts.Extensions.Count = 0 Then Return True
        Dim catMatch = False
        If accepts.Categories.Count > 0 Then
            Dim cat = FileColorRules.CategoryOf(item.Name)
            catMatch = cat.HasValue AndAlso accepts.Categories.Contains(cat.Value)
        End If
        Dim extMatch = False
        If accepts.Extensions.Count > 0 Then
            Dim rawExt = If(Not String.IsNullOrEmpty(item.Ext), item.Ext, PanelItem.ExtensionOf(item.Name))
            Dim ext = If(rawExt, "").Trim().TrimStart("."c).ToLowerInvariant()
            extMatch = ext.Length > 0 AndAlso accepts.Extensions.Contains(ext, StringComparer.OrdinalIgnoreCase)
        End If
        Return catMatch OrElse extMatch
    End Function

    ' ---- cache v3 JSON serialization --------------------------------------------------------------

    Public Function ToCacheJson() As JsonObject
        Dim acceptsObj As New JsonObject From {
            {"items", FormatAcceptsItems(Accepts.Items)}
        }
        If Accepts.HasCategoryFilter Then
            acceptsObj("hasCategoryFilter") = True
        End If
        If Accepts.Categories.Count > 0 Then
            Dim cats As New JsonArray()
            For Each c In Accepts.Categories
                cats.Add(FormatCategory(c))
            Next
            acceptsObj("categories") = cats
        End If
        If Accepts.Extensions.Count > 0 Then
            Dim exts As New JsonArray()
            For Each e In Accepts.Extensions
                exts.Add(e)
            Next
            acceptsObj("extensions") = exts
        End If
        If Accepts.Min > 0 Then acceptsObj("min") = Accepts.Min
        If Accepts.Max > 0 Then acceptsObj("max") = Accepts.Max

        Dim inputObj As New JsonObject()
        If Input.OptionName.Length > 0 Then inputObj("option") = Input.OptionName
        If Input.Positional Then inputObj("positional") = True
        If Input.ListFileOption.Length > 0 Then inputObj("listFile") = Input.ListFileOption
        If Input.PerItem Then inputObj("perItem") = True

        Dim placementObj As New JsonObject From {
            {"kind", FormatPlacementKind(Placement.Kind)}
        }
        If Placement.Group.Length > 0 Then placementObj("group") = Placement.Group
        If Placement.Order <> 0 Then placementObj("order") = Placement.Order
        If Placement.SuggestedKey.Length > 0 Then placementObj("suggestedKey") = Placement.SuggestedKey

        Dim obj As New JsonObject From {
            {"verb", Verb},
            {"accepts", acceptsObj},
            {"effect", FormatEffect(Effect)}
        }
        If Exe.Length > 0 Then obj("exe") = Exe
        If Risk.Length > 0 Then obj("risk") = Risk
        If Forward.Length > 0 AndAlso Not String.Equals(Forward, "always", StringComparison.OrdinalIgnoreCase) Then obj("forward") = Forward
        If ColdStart.Length > 0 Then obj("coldStart") = ColdStart
        If Wait.Length > 0 AndAlso Not String.Equals(Wait, "done", StringComparison.OrdinalIgnoreCase) Then obj("wait") = Wait
        If TimeoutMs > 0 Then obj("timeoutMs") = TimeoutMs
        If Interactive Then obj("interactive") = True
        If Target.Length > 0 Then obj("target") = Target
        If IsRealInput Then obj("isRealInput") = True
        If Audience.Length > 0 AndAlso Not String.Equals(Audience, "user", StringComparison.OrdinalIgnoreCase) Then obj("audience") = Audience
        If Summary.Length > 0 Then obj("summary") = Summary
        If HasJsonArg Then obj("hasJsonArg") = True
        If HasResultArg Then obj("hasResultArg") = True
        If inputObj.Count > 0 Then obj("input") = inputObj
        If OutputOption.Length > 0 Then obj("outputOption") = OutputOption
        If OutputKind.Length > 0 Then obj("outputKind") = OutputKind
        If ProgressEvents Then obj("progressEvents") = True
        If Meaning.Length > 0 Then obj("meaning") = Meaning
        If Title.Length > 0 Then obj("title") = Title
        If Placement.Kind <> DeclaredActionPlacementKind.None OrElse Placement.Group.Length > 0 OrElse
           Placement.Order <> 0 OrElse Placement.SuggestedKey.Length > 0 Then
            obj("placement") = placementObj
        End If
        Return obj
    End Function

    Public Shared Function FromCacheJson(obj As JsonObject) As DeclaredFileAction
        If obj Is Nothing Then Return Nothing
        Dim verb = ""
        If Not TryReadNonEmptyString(obj, "verb", verb) Then Return Nothing

        Dim acceptsNode As JsonNode = Nothing
        If Not obj.TryGetPropertyValue("accepts", acceptsNode) Then Return Nothing
        Dim acceptsObj = TryCast(acceptsNode, JsonObject)
        If acceptsObj Is Nothing Then Return Nothing
        Dim accepts = ParseAccepts(acceptsObj)
        If accepts Is Nothing Then Return Nothing
        Dim hasCatFilter = False
        If TryReadOptionalBool(acceptsObj, "hasCategoryFilter", hasCatFilter) AndAlso hasCatFilter Then
            accepts.HasCategoryFilter = True
        End If

        Dim effect = DeclaredActionEffect.Reads
        If Not TryParseEffect(obj, effect) Then Return Nothing

        Dim title = ""
        If Not TryReadOptionalString(obj, "title", title) Then Return Nothing
        title = title.Trim()
        If title.Length > MaxTitleLength Then Return Nothing

        Dim input As DeclaredActionInput = Nothing
        If Not TryParseInput(obj, input) Then Return Nothing

        Dim placement As DeclaredActionPlacement = Nothing
        If Not TryParsePlacement(obj, placement) Then Return Nothing

        Dim action As New DeclaredFileAction With {
            .Verb = verb.Trim(),
            .Accepts = accepts,
            .Input = input,
            .Effect = effect,
            .Title = title,
            .Placement = placement
        }

        Dim s = ""
        If TryReadOptionalString(obj, "exe", s) Then action.Exe = s.Trim()
        If TryReadOptionalString(obj, "risk", s) Then action.Risk = s.Trim()
        If TryReadOptionalString(obj, "forward", s) AndAlso s.Trim().Length > 0 Then action.Forward = s.Trim()
        If TryReadOptionalString(obj, "coldStart", s) Then action.ColdStart = s.Trim()
        If TryReadOptionalString(obj, "wait", s) AndAlso s.Trim().Length > 0 Then action.Wait = s.Trim()
        If TryReadOptionalString(obj, "target", s) Then action.Target = s.Trim()
        If TryReadOptionalString(obj, "audience", s) AndAlso s.Trim().Length > 0 Then action.Audience = s.Trim()
        If TryReadOptionalString(obj, "summary", s) Then action.Summary = s.Trim()
        If TryReadOptionalString(obj, "outputOption", s) Then action.OutputOption = s.Trim()
        If TryReadOptionalString(obj, "outputKind", s) Then action.OutputKind = s.Trim()
        If TryReadOptionalString(obj, "meaning", s) Then action.Meaning = s.Trim()

        Dim n = 0
        If TryReadOptionalInt(obj, "timeoutMs", n) AndAlso n > 0 Then action.TimeoutMs = n

        Dim b = False
        If TryReadOptionalBool(obj, "interactive", b) Then action.Interactive = b
        If TryReadOptionalBool(obj, "isRealInput", b) Then action.IsRealInput = b
        If TryReadOptionalBool(obj, "hasJsonArg", b) Then action.HasJsonArg = b
        If TryReadOptionalBool(obj, "hasResultArg", b) Then action.HasResultArg = b
        If TryReadOptionalBool(obj, "progressEvents", b) Then action.ProgressEvents = b
        Return action
    End Function

    ' ---- parsing helpers --------------------------------------------------------------------------

    Private Shared Function ParseAccepts(acceptsObj As JsonObject) As DeclaredActionAccepts
        Dim accepts As New DeclaredActionAccepts()
        Dim hasItems = False

        Dim itemsNode As JsonNode = Nothing
        If acceptsObj.TryGetPropertyValue("items", itemsNode) AndAlso itemsNode IsNot Nothing Then
            Dim itemsText = ""
            If Not TryNodeString(itemsNode, itemsText) Then Return Nothing
            Dim parsedItems As DeclaredAcceptsItems
            If Not TryParseAcceptsItems(itemsText, parsedItems) Then Return Nothing
            accepts.Items = parsedItems
            hasItems = True
        End If

        Dim catsNode As JsonNode = Nothing
        If acceptsObj.TryGetPropertyValue("categories", catsNode) AndAlso catsNode IsNot Nothing Then
            Dim catsArr = TryCast(catsNode, JsonArray)
            If catsArr Is Nothing Then Return Nothing
            If catsArr.Count > 0 Then accepts.HasCategoryFilter = True
            For Each el In catsArr
                Dim rawCat = ""
                If Not TryNodeString(el, rawCat) OrElse String.IsNullOrWhiteSpace(rawCat) Then Return Nothing
                Dim cat As MediaCategory
                If TryParseCategory(rawCat, cat) AndAlso Not accepts.Categories.Contains(cat) Then
                    accepts.Categories.Add(cat)
                End If
            Next
        End If

        Dim extsNode As JsonNode = Nothing
        If acceptsObj.TryGetPropertyValue("extensions", extsNode) AndAlso extsNode IsNot Nothing Then
            Dim extsArr = TryCast(extsNode, JsonArray)
            If extsArr Is Nothing Then Return Nothing
            Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
            For Each el In extsArr
                Dim rawExt = ""
                If Not TryNodeString(el, rawExt) OrElse String.IsNullOrWhiteSpace(rawExt) Then Return Nothing
                Dim clean = rawExt.Trim().TrimStart("."c).ToLowerInvariant()
                If clean.Length = 0 Then Return Nothing
                If seen.Add(clean) Then accepts.Extensions.Add(clean)
            Next
        End If

        If Not hasItems AndAlso Not accepts.HasCategoryFilter AndAlso accepts.Extensions.Count = 0 Then
            Return Nothing
        End If

        Dim minVal = 0
        If acceptsObj.ContainsKey("min") AndAlso acceptsObj("min") IsNot Nothing Then
            If Not TryReadStrictInt(acceptsObj("min"), minVal) OrElse minVal < 0 Then Return Nothing
        End If
        Dim maxVal = 0
        If acceptsObj.ContainsKey("max") AndAlso acceptsObj("max") IsNot Nothing Then
            If Not TryReadStrictInt(acceptsObj("max"), maxVal) OrElse maxVal < 0 Then Return Nothing
        End If
        If minVal > 0 AndAlso maxVal > 0 AndAlso minVal > maxVal Then Return Nothing
        accepts.Min = minVal
        accepts.Max = maxVal
        Return accepts
    End Function

    Private Shared Function TryParseInput(parent As JsonObject, ByRef input As DeclaredActionInput) As Boolean
        input = New DeclaredActionInput()
        Dim node As JsonNode = Nothing
        If Not parent.TryGetPropertyValue("input", node) OrElse node Is Nothing Then
            input.Positional = True
            Return True
        End If
        Dim jv = TryCast(node, JsonValue)
        If jv IsNot Nothing Then
            Dim optName = ""
            If Not jv.TryGetValue(optName) Then Return False
            input.OptionName = If(optName, "").Trim()
            input.Positional = (input.OptionName.Length = 0)
            Return True
        End If
        Dim obj = TryCast(node, JsonObject)
        If obj Is Nothing Then Return False

        Dim optVal = ""
        For Each key In {"option", "arg", "name"}
            If obj.ContainsKey(key) AndAlso obj(key) IsNot Nothing Then
                If Not TryNodeString(obj(key), optVal) Then Return False
                If optVal.Trim().Length > 0 Then
                    input.OptionName = optVal.Trim()
                    Exit For
                End If
            End If
        Next
        Dim listFile = ""
        If obj.ContainsKey("listFile") AndAlso obj("listFile") IsNot Nothing Then
            If Not TryNodeString(obj("listFile"), listFile) Then Return False
            input.ListFileOption = listFile.Trim()
        End If
        Dim perItem = False
        If obj.ContainsKey("perItem") AndAlso obj("perItem") IsNot Nothing Then
            If Not TryReadStrictBool(obj("perItem"), perItem) Then Return False
            input.PerItem = perItem
        End If
        Dim hasPositional = False
        Dim positional = False
        If obj.ContainsKey("positional") AndAlso obj("positional") IsNot Nothing Then
            If Not TryReadStrictBool(obj("positional"), positional) Then Return False
            hasPositional = True
            input.Positional = positional
        End If
        If Not hasPositional AndAlso input.OptionName.Length = 0 AndAlso input.ListFileOption.Length = 0 Then
            input.Positional = True
        End If
        Return True
    End Function

    Private Shared Function TryParseEffect(parent As JsonObject, ByRef effect As DeclaredActionEffect) As Boolean
        effect = DeclaredActionEffect.Reads
        Dim node As JsonNode = Nothing
        If Not parent.TryGetPropertyValue("effect", node) OrElse node Is Nothing Then Return True
        Dim text = ""
        If Not TryNodeString(node, text) Then Return False
        Select Case text.Trim().ToLowerInvariant()
            Case "reads" : effect = DeclaredActionEffect.Reads
            Case "creates-beside" : effect = DeclaredActionEffect.CreatesBeside
            Case "creates-in" : effect = DeclaredActionEffect.CreatesIn
            Case "changes-in-place" : effect = DeclaredActionEffect.ChangesInPlace
            Case "moves" : effect = DeclaredActionEffect.Moves
            Case "deletes" : effect = DeclaredActionEffect.Deletes
            Case "sends" : effect = DeclaredActionEffect.Sends
            Case Else : Return False
        End Select
        Return True
    End Function

    Private Shared Function TryParseOutput(parent As JsonObject, ByRef optionName As String, ByRef kind As String) As Boolean
        optionName = ""
        kind = ""
        Dim node As JsonNode = Nothing
        If Not parent.TryGetPropertyValue("output", node) OrElse node Is Nothing Then Return True
        Dim jv = TryCast(node, JsonValue)
        If jv IsNot Nothing Then
            Dim s = ""
            If Not jv.TryGetValue(s) Then Return False
            optionName = If(s, "").Trim()
            Return True
        End If
        Dim obj = TryCast(node, JsonObject)
        If obj Is Nothing Then Return False
        For Each key In {"option", "name", "arg"}
            If obj.ContainsKey(key) AndAlso obj(key) IsNot Nothing Then
                Dim s = ""
                If Not TryNodeString(obj(key), s) Then Return False
                If s.Trim().Length > 0 Then
                    optionName = s.Trim()
                    Exit For
                End If
            End If
        Next
        If obj.ContainsKey("kind") AndAlso obj("kind") IsNot Nothing Then
            Dim k = ""
            If Not TryNodeString(obj("kind"), k) Then Return False
            kind = k.Trim()
        End If
        Return True
    End Function

    Private Shared Function TryParseProgress(parent As JsonObject, ByRef events As Boolean) As Boolean
        events = False
        Dim node As JsonNode = Nothing
        If Not parent.TryGetPropertyValue("progress", node) OrElse node Is Nothing Then Return True
        Dim obj = TryCast(node, JsonObject)
        If obj Is Nothing Then Return False
        If obj.ContainsKey("events") AndAlso obj("events") IsNot Nothing Then
            If Not TryReadStrictBool(obj("events"), events) Then Return False
        End If
        Return True
    End Function

    Private Shared Function TryParsePlacement(parent As JsonObject, ByRef placement As DeclaredActionPlacement) As Boolean
        placement = New DeclaredActionPlacement()
        Dim node As JsonNode = Nothing
        If Not parent.TryGetPropertyValue("placement", node) OrElse node Is Nothing Then Return True
        Dim jv = TryCast(node, JsonValue)
        If jv IsNot Nothing Then
            Dim s = ""
            If Not jv.TryGetValue(s) Then Return False
            Dim kind As DeclaredActionPlacementKind
            If Not TryParsePlacementKind(s, kind) Then Return False
            placement.Kind = kind
            Return True
        End If
        Dim obj = TryCast(node, JsonObject)
        If obj Is Nothing Then Return False
        For Each key In {"where", "surface", "scope", "kind"}
            If obj.ContainsKey(key) AndAlso obj(key) IsNot Nothing Then
                Dim s = ""
                If Not TryNodeString(obj(key), s) Then Return False
                Dim kind As DeclaredActionPlacementKind
                If Not TryParsePlacementKind(s, kind) Then Return False
                placement.Kind = kind
                Exit For
            End If
        Next
        If obj.ContainsKey("group") AndAlso obj("group") IsNot Nothing Then
            Dim g = ""
            If Not TryNodeString(obj("group"), g) Then Return False
            placement.Group = g.Trim()
        End If
        If obj.ContainsKey("order") AndAlso obj("order") IsNot Nothing Then
            Dim ord = 0
            If Not TryReadStrictInt(obj("order"), ord) Then Return False
            placement.Order = ord
        End If
        For Each key In {"key", "suggestedKey", "shortcut"}
            If obj.ContainsKey(key) AndAlso obj(key) IsNot Nothing Then
                Dim k = ""
                If Not TryNodeString(obj(key), k) Then Return False
                If k.Trim().Length > 0 Then
                    placement.SuggestedKey = k.Trim()
                    Exit For
                End If
            End If
        Next
        Return True
    End Function

    Private Shared Function TryParseAcceptsItems(text As String, ByRef value As DeclaredAcceptsItems) As Boolean
        Select Case If(text, "").Trim().ToLowerInvariant()
            Case "file" : value = DeclaredAcceptsItems.File
            Case "files" : value = DeclaredAcceptsItems.Files
            Case "folder" : value = DeclaredAcceptsItems.Folder
            Case "tree" : value = DeclaredAcceptsItems.Tree
            Case "panel" : value = DeclaredAcceptsItems.Panel
            Case Else : Return False
        End Select
        Return True
    End Function

    Private Shared Function TryParseCategory(text As String, ByRef value As MediaCategory) As Boolean
        Select Case If(text, "").Trim().ToLowerInvariant()
            Case "image" : value = MediaCategory.Image
            Case "video" : value = MediaCategory.Video
            Case "audio" : value = MediaCategory.Audio
            Case "book" : value = MediaCategory.Book
            Case "stream" : value = MediaCategory.Stream
            Case "container" : value = MediaCategory.Container
            Case "document" : value = MediaCategory.Document
            Case "unknown" : value = MediaCategory.Unknown
            Case Else : Return False
        End Select
        Return True
    End Function

    Private Shared Function TryParsePlacementKind(text As String, ByRef value As DeclaredActionPlacementKind) As Boolean
        Select Case If(text, "").Trim().ToLowerInvariant()
            Case "none" : value = DeclaredActionPlacementKind.None
            Case "file" : value = DeclaredActionPlacementKind.File
            Case "folder" : value = DeclaredActionPlacementKind.Folder
            Case "selection" : value = DeclaredActionPlacementKind.Selection
            Case "panel" : value = DeclaredActionPlacementKind.Panel
            Case Else : Return False
        End Select
        Return True
    End Function

    Private Shared Function FormatAcceptsItems(value As DeclaredAcceptsItems) As String
        Select Case value
            Case DeclaredAcceptsItems.File : Return "file"
            Case DeclaredAcceptsItems.Files : Return "files"
            Case DeclaredAcceptsItems.Folder : Return "folder"
            Case DeclaredAcceptsItems.Tree : Return "tree"
            Case DeclaredAcceptsItems.Panel : Return "panel"
            Case Else : Return "files"
        End Select
    End Function

    Private Shared Function FormatCategory(value As MediaCategory) As String
        Select Case value
            Case MediaCategory.Image : Return "image"
            Case MediaCategory.Video : Return "video"
            Case MediaCategory.Audio : Return "audio"
            Case MediaCategory.Book : Return "book"
            Case MediaCategory.Stream : Return "stream"
            Case MediaCategory.Container : Return "container"
            Case MediaCategory.Document : Return "document"
            Case Else : Return "unknown"
        End Select
    End Function

    Private Shared Function FormatEffect(value As DeclaredActionEffect) As String
        Select Case value
            Case DeclaredActionEffect.Reads : Return "reads"
            Case DeclaredActionEffect.CreatesBeside : Return "creates-beside"
            Case DeclaredActionEffect.CreatesIn : Return "creates-in"
            Case DeclaredActionEffect.ChangesInPlace : Return "changes-in-place"
            Case DeclaredActionEffect.Moves : Return "moves"
            Case DeclaredActionEffect.Deletes : Return "deletes"
            Case DeclaredActionEffect.Sends : Return "sends"
            Case Else : Return "reads"
        End Select
    End Function

    Private Shared Function FormatPlacementKind(value As DeclaredActionPlacementKind) As String
        Select Case value
            Case DeclaredActionPlacementKind.File : Return "file"
            Case DeclaredActionPlacementKind.Folder : Return "folder"
            Case DeclaredActionPlacementKind.Selection : Return "selection"
            Case DeclaredActionPlacementKind.Panel : Return "panel"
            Case Else : Return "none"
        End Select
    End Function

    Private Shared Function TryNodeString(node As JsonNode, ByRef value As String) As Boolean
        value = ""
        Dim jv = TryCast(node, JsonValue)
        If jv Is Nothing Then Return False
        Return jv.TryGetValue(value) AndAlso value IsNot Nothing
    End Function

    Private Shared Function TryReadNonEmptyString(obj As JsonObject, key As String, ByRef value As String) As Boolean
        value = ""
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return False
        Return TryNodeString(node, value) AndAlso Not String.IsNullOrWhiteSpace(value)
    End Function

    Private Shared Function TryReadOptionalString(obj As JsonObject, key As String, ByRef value As String) As Boolean
        value = ""
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return True
        Return TryNodeString(node, value)
    End Function

    Private Shared Function TryReadStrictBool(node As JsonNode, ByRef value As Boolean) As Boolean
        value = False
        Dim jv = TryCast(node, JsonValue)
        If jv Is Nothing Then Return False
        Return jv.TryGetValue(value)
    End Function

    Private Shared Function TryReadOptionalBool(obj As JsonObject, key As String, ByRef value As Boolean) As Boolean
        value = False
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return False
        Return TryReadStrictBool(node, value)
    End Function

    Private Shared Function TryReadStrictInt(node As JsonNode, ByRef value As Integer) As Boolean
        value = 0
        Dim jv = TryCast(node, JsonValue)
        If jv Is Nothing Then Return False
        Return jv.TryGetValue(value)
    End Function

    Private Shared Function TryReadOptionalInt(obj As JsonObject, key As String, ByRef value As Integer) As Boolean
        value = 0
        Dim node As JsonNode = Nothing
        If Not obj.TryGetPropertyValue(key, node) OrElse node Is Nothing Then Return False
        Return TryReadStrictInt(node, value)
    End Function
End Class
