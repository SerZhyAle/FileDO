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

    Public Function Build(dict As Dictionary(Of String, String), currentWord As String) As PickerDialog
        Dim entries = OperationGuide.Entries
        Dim candidates As New ListSpec(Of OperationEntry)(
            "operation-picker-list",
            Function(e) e.Word,
            Function(ct) Task.FromResult(Of IReadOnlyList(Of OperationEntry))(entries)) With {
            .Filter = True,
            .FilterText = Function(e) e.Word & " " & T(dict, e.ShortKey),
            .GroupKey = Function(e) e.Group,
            .GroupCaption = Function(g) T(dict, OperationGuide.GroupKey(g)),
            .GroupOrder = Function() OperationGuide.Groups,
            .Columns = {
                New ListColumn(Of OperationEntry)("word", T(dict, "opguide_picker_title"), Function(e) e.Word) With {
                    .MinWidth = 140,
                    .Required = True,
                    .LtrValue = True
                },
                New ListColumn(Of OperationEntry)("desc", T(dict, "purpose_job_commands"), Function(e) T(dict, e.ShortKey)) With {
                    .Weight = 2.5,
                    .MinWidth = 260
                }
            }
        }

        Dim chosenInitial = If(entries.Any(Function(e) String.Equals(e.Word, currentWord, StringComparison.Ordinal)),
                               currentWord,
                               If(entries.Length > 0, entries(0).Word, ""))

        Return New PickerDialog("operation-picker", T(dict, "opguide_picker_title"), PickerKind.Candidates) With {
            .Width = DialogWidth.Wide,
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
        Dim dict = Localization.GetDict(ShellSettings.Language())
        Dim spec = Build(dict, currentWord)
        Dim outcome = KitDialogs.Show(ownerHandle, spec)
        If outcome Is Nothing Then Return New PickerOutcome()
        If String.Equals(outcome.AnswerId, "guide", StringComparison.Ordinal) AndAlso Not String.IsNullOrEmpty(outcome.Picked) Then
            Return New PickerOutcome With {.Result = OperationPickerResult.Guide, .Choice = outcome.Picked}
        End If
        If outcome.IsAffirmative AndAlso Not String.IsNullOrEmpty(outcome.Picked) Then
            Return New PickerOutcome With {.Result = OperationPickerResult.Use, .Choice = outcome.Picked}
        End If
        Return New PickerOutcome()
    End Function

    Private Function T(dict As Dictionary(Of String, String), key As String) As String
        Dim v As String = Nothing
        If dict IsNot Nothing AndAlso dict.TryGetValue(key, v) Then Return Localization.Multiline(v)
        Return Localization.Multiline(Localization.T(key))
    End Function

End Module
