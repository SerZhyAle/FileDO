Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Dialogs
Imports Sza.UiKit.Model

' Modal command picker dialog on Sza.UiKit.Model.PickerDialog (ports filedo_win_vb/OperationPickerDialog).
Public Module OperationPickerDialogSpec

    Public Enum OperationPickerResult
        None
        Use
        Guide
    End Enum

    Public NotInheritable Class PickerOutcome
        Public Property Result As OperationPickerResult = OperationPickerResult.None
        Public Property Choice As String = ""
    End Class

    ' The rows are the commands the Command page builds, read from the command database (FILEDO-0343).
    ' The kit's picker has one search box and no other filter, so the object kinds and the safety
    ' level are columns and part of the searched text: typing "Drive" or "Permanent" narrows the list.
    Public Function Build(dict As Dictionary(Of String, String), currentWord As String,
                          Optional lang As String = Nothing) As PickerDialog
        Dim entries = OperationGuide.Entries.Where(Function(e) OperationGuidePageSpec.OnCommandPage(e)).ToArray()
        ' The minimum widths fit cleanly inside the ExtraWide dialog's 640 px minimum width floor while leaving
        ' room for the two content-sized columns (longest safety badge across all five locales included); at the
        ' 920 px default width the weighted columns share the extra space without mid-word truncation (FILEDO-0817).
        Dim candidates As New ListSpec(Of OperationEntry)(
            "operation-picker-list",
            Function(e) e.Word,
            Function(ct) Task.FromResult(Of IReadOnlyList(Of OperationEntry))(entries)) With {
            .Filter = True,
            .Sizing = ColumnSizing.User,
            .FilterText = Function(e) e.SearchText(lang),
            .GroupKey = Function(e) e.Group,
            .GroupCaption = Function(g) CommandCatalog.GroupLabel(g, lang),
            .GroupOrder = Function() OperationGuide.Groups,
            .Columns = {
                New ListColumn(Of OperationEntry)("word", T(dict, "opguide_col_word"), Function(e) e.Word) With {
                    .MinWidth = 110,
                    .Weight = 0,
                    .Required = True,
                    .LtrValue = True
                },
                New ListColumn(Of OperationEntry)("desc", T(dict, "opguide_col_brief"), Function(e) e.ShortText(lang)) With {
                    .Weight = 2.4,
                    .MinWidth = 220
                },
                New ListColumn(Of OperationEntry)("objects", T(dict, "opguide_col_objects"),
                                                  Function(e) CommandCatalog.ObjectsText(e.Command, lang)) With {
                    .Weight = 1.1,
                    .MinWidth = 110
                },
                New ListColumn(Of OperationEntry)("safety", T(dict, "opguide_col_safety"),
                                                  Function(e) CommandCatalog.SafetyBadge(e.Command.SafetyLevel(), lang)) With {
                    .Weight = 0,
                    .MinWidth = 90
                }
            }
        }

        Dim currentName = OperationGuidePageSpec.RowWordFor(currentWord)
        Dim chosenInitial = If(entries.Any(Function(e) String.Equals(e.Word, currentName, StringComparison.Ordinal)),
                               currentName,
                               If(entries.Length > 0, entries(0).Word, ""))

        Return New PickerDialog("operation-picker", T(dict, "opguide_picker_title"), PickerKind.Candidates) With {
            .Width = DialogWidth.ExtraWide,
            .Subject = T(dict, "opguide_picker_intro"),
            .Initial = chosenInitial,
            .Candidates = candidates,
            .AcceptCaption = T(dict, "opguide_use"),
            .ExtraAnswer = New DialogAnswer("guide", T(dict, "opguide_picker_guide"), AnswerRole.Other) With {
                .Glyph = "app.help"
            }
        }
    End Function

    Public Function Show(ownerHandle As IntPtr, currentWord As String) As PickerOutcome
        Dim lang = ShellSettings.Language()
        Dim dict = Localization.GetDict(lang)
        Dim spec = Build(dict, currentWord, lang)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing Then Return New PickerOutcome()
        If String.Equals(outcome.AnswerId, "guide", StringComparison.Ordinal) AndAlso Not String.IsNullOrEmpty(outcome.Picked) Then
            Return New PickerOutcome With {.Result = OperationPickerResult.Guide, .Choice = outcome.Picked}
        End If
        If outcome.IsAffirmative AndAlso Not String.IsNullOrEmpty(outcome.Picked) Then
            ' The picker lists catalog names; the Command page knows some by its own word ("cd").
            Return New PickerOutcome With {.Result = OperationPickerResult.Use, .Choice = WpfCommandPageView.GuiWordFor(outcome.Picked)}
        End If
        Return New PickerOutcome()
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return Localization.Multiline(Localization.T(key))
    End Function

End Module
