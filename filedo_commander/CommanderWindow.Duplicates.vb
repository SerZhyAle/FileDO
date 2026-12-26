Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' FILEDO-0703: the Find duplicates action opens the review window over the selected folders.
Partial Public Class CommanderWindow

    Private Sub OpenDuplicateReview(c As ActionContext)
        If c.Paths.Count = 0 Then Return
        Dim window As New DuplicateWindow(AddressOf Role, LanguageCode, c.Paths, AddressOf FileDoExe,
                                          AddressOf SubmitDuplicateRemoval,
                                          Path.Combine(CommanderTemp.Base, "filedo_commander_plans")) With {.FontFamily = FontFamily}
        If IsLoaded Then window.Owner = Me
        window.Show()
    End Sub

    ' One review, one job: FileDO's job host runs it, and its journal is the one undo.
    Private Function SubmitDuplicateRemoval(command As List(Of String)) As Boolean
        Dim display = ToolCommands.Display(command)
        StartJob(Function() TypedPlan(display), New JobChoice() With {.Place = JobPlace.Background}, handed:=command)
        Return True
    End Function

End Class
