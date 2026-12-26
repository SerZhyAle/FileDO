Option Strict On
Option Explicit On
Option Infer On

Imports System.IO

' Focused self-tests for FILEDO-0699: shared folder tree model and safe bucket-drop preflight.
Friend Module SelfTestTree

    Friend Sub Run(scratch As String)
        Dim root = Path.Combine(scratch, "tree-test")
        Dim srcDir = Path.Combine(root, "src")
        Dim subDir = Path.Combine(srcDir, "nested")
        Dim bucketDir = Path.Combine(root, "bucket")
        Directory.CreateDirectory(subDir)
        Directory.CreateDirectory(bucketDir)

        Dim fileA = Path.Combine(srcDir, "alpha.txt")
        File.WriteAllText(fileA, "alpha")

        Dim roots = FolderTreeModel.BuildRoots({bucketDir}, {root})
        SelfTest.Check("tree:build-roots-bucket-and-drive",
                       roots.Count = 2 AndAlso roots(0).IsBucket AndAlso Not roots(1).IsBucket AndAlso
                       CommanderWindow.SamePath(roots(0).FullPath, bucketDir))

        Dim children = FolderTreeModel.LoadChildren(roots(1))
        SelfTest.Check("tree:load-children",
                       children.Any(Function(c) CommanderWindow.SamePath(c.FullPath, srcDir)) AndAlso
                       children.Any(Function(c) CommanderWindow.SamePath(c.FullPath, bucketDir)))

        SelfTest.Check("tree:bucket-move-valid",
                       FolderTreeModel.CanDropTo({fileA}, bucketDir))

        SelfTest.Check("tree:no-op-empty-and-same-folder",
                       Not FolderTreeModel.CanDropTo({fileA}, "") AndAlso
                       Not FolderTreeModel.CanDropTo({fileA}, srcDir))

        SelfTest.Check("tree:self-descendant-rejected",
                       Not FolderTreeModel.CanDropTo({srcDir}, subDir) AndAlso
                       Not FolderTreeModel.CanDropTo({srcDir}, srcDir))

        Dim cmd = RunPlanner.Move({fileA}, bucketDir)
        SelfTest.Check("tree:bucket-move-uses-filedo-move-no-overwrite",
                       cmd IsNot Nothing AndAlso cmd.Kind = RunKind.Move AndAlso
                       CommanderWindow.SamePath(cmd.Destination, bucketDir))

        Dim label As New System.Windows.Controls.TextBlock()
        Dim row As New System.Windows.Controls.TreeViewItem() With {.Header = label}
        SelfTest.Check("tree:drop-row-found-from-its-content",
                       CommanderWindow.TreeItemAt(label) Is row AndAlso CommanderWindow.TreeItemAt(Nothing) Is Nothing)

        ' FILEDO-1377: the checks above call the model directly, so a held action went unnoticed.
        Dim win As New CommanderWindow(New SettingsStore(Path.Combine(scratch, "tree-window"), "SELFTEST-PC"))
        Dim action = win.Actions.Find("view.tree")
        Dim tc As New KeyMap(win.Actions, KeyScheme.TotalCommander)
        Dim nc As New KeyMap(win.Actions, KeyScheme.NortonDos)
        SelfTest.Check("tree:action-released-and-runnable",
                       action IsNot Nothing AndAlso Not action.IsHeld AndAlso action.CanRun AndAlso
                       {"Alt+F10", "Ctrl+F8"}.All(Function(c) tc.Resolve(KeyChord.Parse(c)) Is action) AndAlso
                       {"Alt+F10", "Alt+T"}.All(Function(c) nc.Resolve(KeyChord.Parse(c)) Is action))
        SelfTest.Check("tree:action-in-the-menu",
                       win.MenuLayout().Any(Function(m) m.Item2.Contains("view.tree")))
        win.Close()
    End Sub
End Module
