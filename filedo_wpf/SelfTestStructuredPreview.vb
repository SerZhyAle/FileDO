Option Strict On
Option Explicit On
Option Infer On

' The preview model (FILEDO-1335): argument lines, and the trees and tables read from answers in the
' shape `filedo data .. --json` writes (envelope shortened, names replaced with demo ones).
Friend Module SelfTestStructuredPreview

    Friend Sub RunChecks(check As Action(Of String, Boolean, String))
        CheckLines(check)
        CheckTrees(check)
        CheckTable(check)
        CheckRefusals(check)
        CheckView(check)
    End Sub

    Private Sub CheckLines(check As Action(Of String, Boolean, String))
        Dim line = Function(request As PreviewRequest) ArgQuoting.JoinArgs(request.Args)

        Dim joined = line(StructuredPreview.Request("D:\My Data\a.json", 10))
        check("preview:line-document", joined = "data get ""D:\My Data\a.json"" """" --json", joined)
        joined = line(StructuredPreview.Request("D:\a.NDJSON", StructuredPreview.MaxDocumentBytes + 1))
        check("preview:line-journal", joined = "data query D:\a.NDJSON --tail 100 --json", joined)
        joined = line(StructuredPreview.Request("D:\a.log", 10, "ini", "windows-1251"))
        check("preview:line-chosen", joined = "data get D:\a.log """" --json --format ini --encoding windows-1251", joined)
    End Sub

    Private Function Answer(data As String) As String
        Return "{""schemaVersion"":1,""exitCode"":0,""data"":" & data & "}"
    End Function

    ' One node as name=value(children), enough to prove content and order.
    Private Function Shape(node As PreviewNode) As String
        If node Is Nothing Then Return "(none)"
        Dim text = node.Name & "=" & node.Value
        If node.Children.Count > 0 Then text &= "(" & String.Join(",", node.Children.Select(AddressOf Shape)) & ")"
        Return text
    End Function

    Private Sub CheckTrees(check As Action(Of String, Boolean, String))
        Dim tree = Function(format As PreviewFormat, data As String) Shape(StructuredPreview.Read(format, Answer(data)).Tree)

        ' `value` is deliberately rounded: the source text is what must be read.
        Dim got = tree(PreviewFormat.Json,
            "{""raw"":""{\""z\"":9007199254740993,\""a\"":[1,true,null,\""t\""]}"",""value"":{""z"":9007199254740992}}")
        check("preview:json-tree", got = "=(z=9007199254740993,a=([0]=1,[1]=true,[2]=null,[3]=t))", got)

        got = tree(PreviewFormat.Xml,
            "{""raw"":""<r b=\""1\""><!--c--><z/><a>9007199254740993</a>tail</r>""}")
        check("preview:xml-tree", got = "r=(@b=1,z=,a=9007199254740993,#text=tail)", got)

        got = tree(PreviewFormat.Ini,
            "{""value"":[{""key"":""top"",""section"":"""",""value"":""0""},{""key"":""k"",""section"":""s"",""value"":""v""}," &
            "{""key"":""j"",""section"":""s"",""value"":""w""}]}")
        check("preview:ini-tree", got = "=(top=0,s=(k=v,j=w))", got)
    End Sub

    Private Sub CheckTable(check As Action(Of String, Boolean, String))
        Dim table = StructuredPreview.Read(PreviewFormat.Jsonl, Answer(
            "{""totalMatched"":250,""damagedCount"":1,""damagedLines"":[7]," &
            """rows"":[{""z"":9007199254740993,""a"":""x""},{""a"":""y"",""n"":{""k"":1}},5]}")).Table
        Dim got = "(none)"
        If table IsNot Nothing Then
            got = String.Join(",", table.Columns) & "|" &
                  String.Join(";", table.Rows.Select(Function(r) String.Join(",", r.Select(Function(c) If(c, "-"))))) &
                  "|" & table.TotalCount & "|" & String.Join(",", table.DamagedLines)
        End If
        check("preview:journal-table",
              got = "z,a,n,value|9007199254740993,x,-,-;-,y,{""k"":1},-;-,-,-,5|250|7", got)
    End Sub

    Private Sub CheckRefusals(check As Action(Of String, Boolean, String))
        Dim kind = Sub(name As String, refusal As PreviewRefusal, expected As PreviewRefusalKind)
                       check("preview:refusal-" & name, refusal IsNot Nothing AndAlso refusal.Kind = expected,
                             If(refusal Is Nothing, "none", refusal.Kind.ToString()))
                   End Sub

        kind("too-large", StructuredPreview.Request("a.xml", StructuredPreview.MaxDocumentBytes + 1).Refusal,
             PreviewRefusalKind.TooLarge)
        kind("unknown-format", StructuredPreview.Request("a.csv", 10).Refusal, PreviewRefusalKind.UnknownFormat)
        kind("command", StructuredPreview.Read(PreviewFormat.Json,
             "{""schemaVersion"":1,""exitCode"":11,""reason"":""target-missing"",""message"":""not found""}").Refusal,
             PreviewRefusalKind.CommandRefused)

        Dim deep = New String("["c, StructuredPreview.MaxDepth + 1) & New String("]"c, StructuredPreview.MaxDepth + 1)
        kind("too-deep", StructuredPreview.Read(PreviewFormat.Json, Answer("{""raw"":""" & deep & """}")).Refusal,
             PreviewRefusalKind.TooDeep)
        kind("no-answer", StructuredPreview.Read(PreviewFormat.Json, "").Refusal, PreviewRefusalKind.Unreadable)
        kind("dtd", StructuredPreview.Read(PreviewFormat.Xml,
             Answer("{""raw"":""<!DOCTYPE r [<!ENTITY e \""x\"">]><r>&e;</r>""}")).Refusal, PreviewRefusalKind.Unreadable)
    End Sub

    ' The view (FILEDO-1336) over a tree, a table and a refusal.
    Private Sub CheckView(check As Action(Of String, Boolean, String))
        Dim view As New StructuredPreviewView()
        Dim top As New PreviewNode With {.Kind = PreviewNodeKind.Object}
        Dim list As New PreviewNode With {.Name = "list", .Kind = PreviewNodeKind.Array}
        For i = 1 To StructuredPreviewView.LevelLimit + 2
            list.Children.Add(New PreviewNode With {.Name = "n" & i, .Kind = PreviewNodeKind.Number, .Value = "7"})
        Next
        top.Children.Add(list)

        view.ShowModel(New PreviewModel With {.Tree = top})
        Dim node = DirectCast(view.Tree.Items(0), System.Windows.Controls.TreeViewItem)
        check("preview:view-lazy", node.Items.Count = 1, node.Items.Count.ToString())
        node.IsExpanded = True
        Dim last = DirectCast(node.Items(node.Items.Count - 1), System.Windows.Controls.TreeViewItem)
        check("preview:view-limit", node.Items.Count = StructuredPreviewView.LevelLimit + 1 AndAlso
              CStr(last.Header) = Localization.Format(Localization.T("preview_more_fmt"), 2), CStr(last.Header))
        DirectCast(node.Items(0), System.Windows.Controls.TreeViewItem).IsSelected = True
        check("preview:view-copy-value", view.SelectionText() = "7", If(view.SelectionText(), "(none)"))

        Dim table As New PreviewTable With {.TotalCount = 250, .DamagedCount = 1}
        table.Columns.AddRange({"a", "b"})
        table.Rows.Add({"x", Nothing})
        table.DamagedLines.Add(7)
        view.ShowModel(New PreviewModel With {.Table = table})
        view.Table.SelectedIndex = 0
        check("preview:view-table", view.Table.Items.Count = 1 AndAlso view.Note.Text.Contains("250") AndAlso
              view.Damaged.Text.EndsWith("7", StringComparison.Ordinal) AndAlso view.SelectionText() = "x" & vbTab,
              view.Note.Text & " | " & view.Damaged.Text)

        view.ShowModel(New PreviewModel With {.Refusal = New PreviewRefusal With {.Kind = PreviewRefusalKind.TooLarge}})
        check("preview:view-refusal", view.Note.Text = Localization.T("preview_refusal_toolarge") AndAlso
              view.Tree.Visibility <> System.Windows.Visibility.Visible AndAlso
              view.Table.Visibility <> System.Windows.Visibility.Visible AndAlso view.SelectionText() Is Nothing,
              view.Note.Text)
    End Sub

End Module
