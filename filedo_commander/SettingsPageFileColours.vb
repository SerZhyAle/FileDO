Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' The File colours page (FILEDO-0466): the shipped rules by age and by kind, top to bottom, the first
' match wins, each rule on or off, and the ordered rule list below them (FILEDO-1542): add, edit, delete,
' move up / down, on / off. "Why this colour?" opens
' this page at the row of the rule that painted a file.
Public NotInheritable Class SettingsPageFileColours

    Public Const PageId As String = "file-colours"

    Public Shared Function RowId(ruleId As String) As String
        Return "rule-" & ruleId.Replace("."c, "-"c)
    End Function

    Public Shared Function Build(context As SettingsContext) As PageContent
        Dim age As New SettingGroup("file-colours-age", CommanderText.T("grp.fileColours.age")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Description = CommanderText.T("grp.fileColours.order"),
            .Rows = GroupRows(context, "age.")
        }
        Dim kind As New SettingGroup("file-colours-kind", CommanderText.T("grp.fileColours.kind")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = GroupRows(context, "kind.")
        }
        Dim groups As New List(Of SettingGroup) From {age, kind}
        Dim own = TcColorRules.Read(context.Window.Invoke().Store.SharedPart)
        If own IsNot Nothing Then groups.Insert(0, OwnGroup(context, own.Count))
        Return New ListPage With {.List = RuleList(context), .Above = groups.ToArray(),
                                  .Subscribe = Function(redraw) New LookWatch(context.Window.Invoke(), redraw)}
    End Function

    ' The rules taken over from Total Commander (FILEDO-0556): one switch for every scheme.
    Private Shared Function OwnGroup(context As SettingsContext, count As Integer) As SettingGroup
        ' The row stands inside its group: packaging/write-site-settings.ps1 reads them in this order.
        Return New SettingGroup("file-colours-tc", CommanderText.T("grp.fileColours.tc")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = New SettingBase() {
                New BoolSetting("rule-tc", CommanderText.T("row.fileColours.tcEverywhere")) With {
                    .Description = String.Format(CommanderText.T("row.fileColours.tcCount"), count),
                    .Keywords = SettingsTexts.Words("kw.fileColours"),
                    .HelpAnchor = "colours-age",
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(TcTakeover.RulesEverywhereSetting, False),
                    .Write = Sub(v) context.Window.Invoke().SetTcRulesEverywhere(v),
                    .DefaultValue = Function() False
                }}
        }
    End Function

    ' The colours this scheme gives the group's rules, then one on / off row per rule.
    Private Shared Function GroupRows(context As SettingsContext, prefix As String) As SettingBase()
        Dim ids = FileColorRules.RuleIds.Where(Function(r) r.StartsWith(prefix, StringComparison.Ordinal)).ToList()
        Dim anchor = "colours-" & prefix.TrimEnd("."c)
        Dim colours As New InfoSetting(anchor, CommanderText.T("row.fileColours.scheme")) With {
            .HelpAnchor = anchor,
            .Value = Function() ColoursText(context.Window.Invoke().Look, ids)
        }
        Return New SettingBase() {colours}.Concat(ids.Select(Function(r) Row(context, r))).ToArray()
    End Function

    Friend Shared Function ColoursText(scheme As PanelScheme, ids As IEnumerable(Of String)) As String
        Dim named = ids.Where(Function(r) scheme IsNot Nothing AndAlso scheme.Has(r)).
            Select(Function(r) CommanderText.T("rule." & r) & " " & SchemeEditor.Hex(scheme.ColorOf(r))).ToList()
        Return If(named.Count = 0, CommanderText.T("fileColours.none"), String.Join("; ", named))
    End Function

    Private Shared Function Row(context As SettingsContext, ruleId As String) As SettingBase
        Return New BoolSetting(RowId(ruleId), CommanderText.T("rule." & ruleId)) With {
            .Description = FileColorRules.ExtensionsOf(ruleId),
            .Keywords = SettingsTexts.Words("kw.fileColours"),
            .HelpAnchor = RowId(ruleId),
            .Read = Function() context.Window.Invoke().Rules.IsOn(ruleId),
            .Write = Sub(v) context.Window.Invoke().SetRule(ruleId, v),
            .DefaultValue = Function() True
        }
    End Function

    ' ---- the ordered rule list (FILEDO-1542) -----------------------------------------------------

    Private Shared Function RuleList(context As SettingsContext) As ListSpec(Of ColourRuleEntry)
        Dim load As Func(Of CancellationToken, Task(Of IReadOnlyList(Of ColourRuleEntry))) =
            Function(ct) Task.FromResult(Of IReadOnlyList(Of ColourRuleEntry))(Entries(context.Window.Invoke()).ToList())
        Dim addCmd As New KitCommand("add", CommanderText.T("ucmd.cmd.add"),
                                     Async Function(ctx)
                                         If ctx.Session Is Nothing Then Return
                                         Dim outcome = Await ctx.Session.ShowAsync(RuleDialog(context.Window.Invoke(), Nothing, New DraftValues()))
                                         If outcome.IsAffirmative Then Await ctx.Session.RefreshAsync()
                                     End Function)
        Dim editCmd As New KitCommand("edit", CommanderText.T("ucmd.cmd.edit"),
                                      Async Function(ctx)
                                          If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
                                          Dim w = context.Window.Invoke()
                                          Dim current = w.Rules?.Model.Find(ctx.SelectedKeys(0))
                                          If current Is Nothing Then Return
                                          If Not CanEdit(current) Then
                                              ctx.Session.Notify(CommanderText.T("fileColours.err.tc"), Tone.Warning)
                                              Return
                                          End If
                                          Dim outcome = Await ctx.Session.ShowAsync(RuleDialog(w, current, New DraftValues()))
                                          If outcome.IsAffirmative Then Await ctx.Session.RefreshAsync()
                                      End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim upCmd As New KitCommand("up", CommanderText.T("fileColours.cmd.up"),
                                    Function(ctx)
                                        Move(context.Window.Invoke(), ctx.SelectedKeys, -1)
                                        Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                    End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim downCmd As New KitCommand("down", CommanderText.T("fileColours.cmd.down"),
                                      Function(ctx)
                                          Move(context.Window.Invoke(), ctx.SelectedKeys, 1)
                                          Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                      End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim removeCmd As New KitCommand("remove", CommanderText.T("ucmd.cmd.remove"),
                                        Function(ctx)
                                            Remove(context.Window.Invoke(), ctx.SelectedKeys)
                                            Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                        End Function) With {
            .NeedsSelection = True, .SingleSelection = True,
            .Confirm = Function(ctx) New QuestionDialog("colour-rule-delete", CommanderText.T("page.file-colours"), CommanderText.T("fileColours.ask.delete")) With {
                .Answers = {
                    New DialogAnswer("cancel", CommanderText.T("adv.cancel"), AnswerRole.Cancel) With {.IsDefault = True},
                    New DialogAnswer("delete", CommanderText.T("ucmd.cmd.remove"), AnswerRole.Affirmative)}
            }}
        Return New ListSpec(Of ColourRuleEntry)("colour-rules", Function(e) e.Id, load) With {
            .Columns = {
                New ListColumn(Of ColourRuleEntry)("name", CommanderText.T("fileColours.col.name"), Function(e) DisplayName(e)) With {.Required = True, .Weight = 2, .MinWidth = 140},
                New ListColumn(Of ColourRuleEntry)("when", CommanderText.T("fileColours.col.when"), Function(e) Describe(e)) With {.Required = True, .Weight = 3, .MinWidth = 160, .LtrValue = True}
            },
            .Checked = Function(e) e.Enabled,
            .SetChecked = Sub(e, v) SetEnabled(context.Window.Invoke(), e.Id, v),
            .CheckCaption = CommanderText.T("fileColours.col.on"),
            .Unsorted = Sub()
                        End Sub,
            .FilterText = Function(e) DisplayName(e) & " " & Describe(e),
            .Filter = True,
            .Commands = {addCmd, editCmd, upCmd, downCmd, removeCmd},
            .DefaultCommand = "edit"
        }
    End Function

    Private Shared Function Entries(window As CommanderWindow) As IEnumerable(Of ColourRuleEntry)
        Return If(window.Rules Is Nothing, Enumerable.Empty(Of ColourRuleEntry)(), window.Rules.Model.Entries)
    End Function

    ' A rule taken over from Total Commander carries its own colour and is brought in line with the stored rules, so it
    ' is switched, moved and removed but not edited here.
    Friend Shared Function CanEdit(entry As ColourRuleEntry) As Boolean
        Return entry IsNot Nothing AndAlso entry.Origin <> ColourRuleEntry.OriginTc
    End Function

    Friend Shared Function DisplayName(entry As ColourRuleEntry) As String
        If entry.Origin = ColourRuleEntry.OriginDefault AndAlso (entry.Name.Length = 0 OrElse entry.Name = entry.Id) Then
            Return CommanderText.T("rule." & entry.Slot)
        End If
        Return If(entry.Name.Length > 0, entry.Name, CommanderText.T("fileColours.unnamed"))
    End Function

    ' The conditions of a rule in words, all of which must hold.
    Friend Shared Function Describe(entry As ColourRuleEntry) As String
        Dim parts As New List(Of String)()
        For Each c In entry.Conditions
            Select Case True
                Case TypeOf c Is MaskCondition
                    Dim m = DirectCast(c, MaskCondition)
                    parts.Add(If(m.Exclude.Length > 0, m.Include & " " & CommanderText.T("fileColours.except") & " " & m.Exclude, m.Include))
                Case TypeOf c Is KindCondition
                    parts.Add(CommanderText.T("rule." & DirectCast(c, KindCondition).Value))
                Case TypeOf c Is AttributeCondition
                    parts.Add(DirectCast(c, AttributeCondition).Flags)
                Case TypeOf c Is AgeCondition
                    parts.Add(String.Format(CultureInfo.CurrentCulture, CommanderText.T("fileColours.ageMinutes"), Minutes(DirectCast(c, AgeCondition))))
                Case TypeOf c Is ColumnValueColourCondition
                    Dim col = DirectCast(c, ColumnValueColourCondition)
                    Dim opLabel = ColumnValueOperators.DisplayLabel(col.Op)
                    If ColumnValueOperators.RequiresValue(col.Op) Then
                        parts.Add(col.FieldId & " " & opLabel & " " & col.Value)
                    Else
                        parts.Add(col.FieldId & " " & opLabel)
                    End If
                Case Else
                    parts.Add(c.Kind)
            End Select
        Next
        Return String.Join("; ", parts)
    End Function

    Private Shared Function Minutes(c As AgeCondition) As String
        Return Math.Ceiling(c.MaxAge.TotalMinutes).ToString("0", CultureInfo.InvariantCulture)
    End Function

    Friend Shared Sub SetEnabled(window As CommanderWindow, id As String, value As Boolean)
        Dim entry = window.Rules?.Model.Find(id)
        If entry Is Nothing OrElse entry.Enabled = value Then Return
        entry.Enabled = value
        window.KeepRules()
    End Sub

    ' Moves the one selected rule up (-1) or down (+1) the order; False at either end.
    Friend Shared Function Move(window As CommanderWindow, keys As IReadOnlyList(Of String), offset As Integer) As Boolean
        If window.Rules Is Nothing OrElse keys.Count <> 1 Then Return False
        Dim all = window.Rules.Model.Entries
        Dim index = all.FindIndex(Function(e) e.Id = keys(0))
        Dim target = index + offset
        If index < 0 OrElse target < 0 OrElse target >= all.Count Then Return False
        Dim entry = all(index)
        all.RemoveAt(index)
        all.Insert(target, entry)
        window.KeepRules()
        Return True
    End Function

    Friend Shared Function Remove(window As CommanderWindow, keys As IReadOnlyList(Of String)) As Boolean
        If window.Rules Is Nothing OrElse keys.Count <> 1 Then Return False
        If window.Rules.Model.Entries.RemoveAll(Function(e) e.Id = keys(0)) = 0 Then Return False
        window.KeepRules()
        Return True
    End Function

    ' ---- the editor dialog -----------------------------------------------------------------------

    Private Shared Function First(Of T As IColourCondition)(entry As ColourRuleEntry) As T
        Return If(entry Is Nothing, Nothing, entry.Conditions.OfType(Of T)().FirstOrDefault())
    End Function

    Friend Shared Function RuleDialog(window As CommanderWindow, existing As ColourRuleEntry, draft As DraftValues) As EditorDialog
        Dim mask = First(Of MaskCondition)(existing)
        Dim kind = First(Of KindCondition)(existing)
        Dim attr = First(Of AttributeCondition)(existing)
        Dim age = First(Of AgeCondition)(existing)
        Dim colCond = First(Of ColumnValueColourCondition)(existing)
        Dim colChoices = Function() As ChoiceItem()
                             Dim items As New List(Of ChoiceItem) From {New ChoiceItem("", CommanderText.T("fileColours.any"))}
                             Dim seen As New HashSet(Of String)(StringComparer.OrdinalIgnoreCase)
                             If window?.ColumnRegistry IsNot Nothing Then
                                 For Each f In window.ColumnRegistry.AllFields()
                                     If seen.Add(f.Id) Then items.Add(New ChoiceItem(f.Id, f.DisplayHeader() & " (" & f.Id & ")"))
                                 Next
                             End If
                             If colCond IsNot Nothing AndAlso colCond.FieldId.Length > 0 AndAlso seen.Add(colCond.FieldId) Then
                                 items.Add(New ChoiceItem(colCond.FieldId, colCond.FieldId))
                             End If
                             Return items.ToArray()
                         End Function
        Dim opChoices = Function() As ChoiceItem()
                            Return ColumnValueOperators.All.Select(Function(op) New ChoiceItem(op, ColumnValueOperators.DisplayLabel(op))).ToArray()
                        End Function
        Dim rows As New List(Of SettingBase) From {
            New TextSetting("name", CommanderText.T("fileColours.col.name")) With {
                .HelpAnchor = "colours-rules",
                .Read = Function() If(existing Is Nothing, "", DisplayName(existing)),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New TextSetting("include", CommanderText.T("fileColours.field.include")) With {
                .Description = CommanderText.T("fileColours.field.include.hint"),
                .HelpAnchor = "colours-rules",
                .Read = Function() If(mask Is Nothing, "", mask.Include),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New TextSetting("exclude", CommanderText.T("fileColours.field.exclude")) With {
                .HelpAnchor = "colours-rules",
                .Read = Function() If(mask Is Nothing, "", mask.Exclude),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New ChoiceSetting("kind", CommanderText.T("fileColours.field.kind")) With {
                .HelpAnchor = "colours-rules",
                .Choices = Function() New ChoiceItem() {New ChoiceItem("", CommanderText.T("fileColours.any"))}.
                    Concat(FileColorRules.RuleIds.Where(Function(r) r.StartsWith("kind.", StringComparison.Ordinal)).
                           Select(Function(r) New ChoiceItem(r, CommanderText.T("rule." & r)))).ToArray(),
                .Read = Function() If(kind Is Nothing, "", kind.Value),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New TextSetting("attr", CommanderText.T("fileColours.field.attr")) With {
                .Description = CommanderText.T("fileColours.field.attr.hint"),
                .HelpAnchor = "colours-rules",
                .Read = Function() If(attr Is Nothing, "", attr.Flags),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New TextSetting("age", CommanderText.T("fileColours.field.age")) With {
                .Description = CommanderText.T("fileColours.field.age.hint"),
                .HelpAnchor = "colours-rules",
                .Read = Function() If(age Is Nothing, "", Minutes(age)),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New ChoiceSetting("colField", CommanderText.T("fileColours.field.colField")) With {
                .HelpAnchor = "colours-rules",
                .Choices = colChoices,
                .Read = Function() If(colCond Is Nothing, "", colCond.FieldId),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            },
            New ChoiceSetting("colOp", CommanderText.T("fileColours.field.colOp")) With {
                .HelpAnchor = "colours-rules",
                .Choices = opChoices,
                .Read = Function() If(colCond Is Nothing, ColumnValueOperators.ContainsOp, colCond.Op),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ColumnValueOperators.ContainsOp
            },
            New TextSetting("colValue", CommanderText.T("fileColours.field.colValue")) With {
                .Description = CommanderText.T("fileColours.field.colValue.hint"),
                .HelpAnchor = "colours-rules",
                .Read = Function() If(colCond Is Nothing, "", colCond.Value),
                .Write = Sub(v)
                         End Sub,
                .DefaultValue = Function() ""
            }
        }
        Dim save As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)) =
            Function(values, ct)
                Dim problemField As String = Nothing
                Dim problem = SaveRule(window, existing?.Id, values.Get(Of String)("name"), values.Get(Of String)("include"),
                                       values.Get(Of String)("exclude"), values.Get(Of String)("kind"),
                                       values.Get(Of String)("attr"), values.Get(Of String)("age"), problemField,
                                       values.Get(Of String)("colField"), values.Get(Of String)("colOp"), values.Get(Of String)("colValue"))
                If problem IsNot Nothing Then Return Task.FromResult(DraftResult.Refused(problemField, problem))
                Return Task.FromResult(DraftResult.Applied)
            End Function
        Dim title = If(existing Is Nothing, CommanderText.T("fileColours.dlg.addTitle"),
                       String.Format(CultureInfo.CurrentCulture, CommanderText.T("fileColours.dlg.editTitle"), DisplayName(existing)))
        Dim body As New SettingGroup("body", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = rows.ToArray()
        }
        Return New EditorDialog("colour-rule-edit", title, {body}, save) With {.SaveCaption = CommanderText.T("ucmd.dlg.save"), .Draft = draft}
    End Function

    ' Validates and stores one rule: a new one goes to the end of the list. Returns Nothing on success, else the reason
    ' and, in field, the row to mark. A condition of a type the dialog does not show (Total Commander, unknown) stays.
    Friend Shared Function SaveRule(window As CommanderWindow, existingId As String, name As String, include As String,
                                    exclude As String, kind As String, attr As String, age As String, ByRef field As String,
                                    Optional colField As String = "", Optional colOp As String = "", Optional colValue As String = "") As String
        Dim rules = window.Rules
        If rules Is Nothing Then Return CommanderText.T("bars.refused.read")
        Dim conditions As New List(Of IColourCondition)()
        If If(include, "").Trim().Length > 0 Then
            conditions.Add(New MaskCondition(include.Trim(), If(exclude, "").Trim()))
        ElseIf If(exclude, "").Trim().Length > 0 Then
            field = "include"
            Return CommanderText.T("fileColours.err.include")
        End If
        If If(kind, "").Trim().Length > 0 Then conditions.Add(New KindCondition(kind.Trim()))
        If If(attr, "").Trim().Length > 0 Then
            Dim made As New AttributeCondition(attr)
            Dim unknown = made.Flags.Split(","c, StringSplitOptions.RemoveEmptyEntries).FirstOrDefault(Function(f) Not AttributeCondition.Names.Contains(f))
            If unknown IsNot Nothing Then
                field = "attr"
                Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("fileColours.err.attr"), unknown)
            End If
            conditions.Add(made)
        End If
        If If(age, "").Trim().Length > 0 Then
            Dim minutes As Double
            If Not Double.TryParse(age.Trim(), NumberStyles.Float, CultureInfo.InvariantCulture, minutes) OrElse minutes <= 0 OrElse minutes > 5256000 Then
                field = "age"
                Return CommanderText.T("fileColours.err.age")
            End If
            conditions.Add(New AgeCondition(TimeSpan.FromMinutes(minutes)))
        End If
        Dim cleanColField = If(colField, "").Trim()
        Dim cleanColValue = If(colValue, "")
        If cleanColField.Length > 0 Then
            Dim normOp = ColumnValueOperators.Normalize(If(String.IsNullOrWhiteSpace(colOp), ColumnValueOperators.ContainsOp, colOp))
            If String.IsNullOrEmpty(normOp) Then
                field = "colOp"
                Return CommanderText.T("fileColours.err.colOp")
            End If
            If ColumnValueOperators.RequiresValue(normOp) AndAlso String.IsNullOrWhiteSpace(cleanColValue) Then
                field = "colValue"
                Return CommanderText.T("fileColours.err.colValue")
            End If
            conditions.Add(New ColumnValueColourCondition(cleanColField, normOp, cleanColValue))
        ElseIf Not String.IsNullOrWhiteSpace(cleanColValue) Then
            field = "colField"
            Return CommanderText.T("fileColours.err.colField")
        End If
        Dim target = If(String.IsNullOrEmpty(existingId), Nothing, rules.Model.Find(existingId))
        If conditions.Count = 0 Then
            field = "include"
            Return CommanderText.T("fileColours.err.none")
        End If
        Dim cleanName = If(name, "").Trim()
        If cleanName.Length = 0 Then
            field = "name"
            Return CommanderText.T("fileColours.err.name")
        End If
        If target Is Nothing Then
            target = rules.Model.Add(New ColourRuleEntry() With {.Name = cleanName, .Origin = ColourRuleEntry.OriginUser})
            target.Slot = target.Id
        Else
            Dim keep = target.Conditions.Where(Function(c) Not (TypeOf c Is MaskCondition OrElse TypeOf c Is KindCondition OrElse
                                                                  TypeOf c Is AttributeCondition OrElse TypeOf c Is AgeCondition OrElse
                                                                  TypeOf c Is ColumnValueColourCondition)).ToList()
            target.Conditions.Clear()
            conditions.AddRange(keep)
            target.Name = cleanName
        End If
        target.Conditions.AddRange(conditions)
        window.KeepRules()
        Return Nothing
    End Function
End Class
