Option Strict On
Option Explicit On
Option Infer On

Imports System.Globalization
Imports System.Threading
Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Settings > Programs > Add-ons (FILEDO-1535): lists starter and owner-installed out-of-process
' add-ons with owner-only install, enable/disable toggle, remove (external only, never deletes
' files on disk), per-add-on time limit, and the Store-build policy notice.
Public NotInheritable Class SettingsPageAddons

    Public Const PageId As String = "add-ons"

    ' Test seam so self-tests never open an OS file dialog.
    Friend Shared Property PickManifestOverride As Func(Of String)

    Public NotInheritable Class AddonListItem
        Public Property Id As String = ""
        Public Property Name As String = ""
        Public Property Version As String = ""
        Public Property KindsText As String = ""
        Public Property Enabled As Boolean
        Public Property TimeoutSeconds As Integer = AddonManifest.DefaultTimeoutSecondsValue
        Public Property IsStarter As Boolean
        Public Property StoreBlocked As Boolean
        Public Property LoadProblem As String
        Public Property ManifestPath As String = ""
        Public Property StatusText As String = ""
    End Class

    Public Shared Function Build(context As SettingsContext) As PageContent
        Dim policyGroup As New SettingGroup("addons-policy", CommanderText.T("grp.addons.policy")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New InfoSetting("addons-store-notice", CommanderText.T("row.addons.storeNotice")) With {
                    .HelpAnchor = "addons-store-notice",
                    .Keywords = SettingsTexts.Words("kw.addons"),
                    .VisibleWhen = Function() CommanderPlace.IsStoreBuild(),
                    .Tone = Function() Tone.Warning,
                    .Value = Function() AddonTexts.T("addon.storeBlocked")
                },
                New InfoSetting("addons-owner-policy", CommanderText.T("row.addons.ownerOnly")) With {
                    .HelpAnchor = "addons-owner-policy",
                    .Keywords = SettingsTexts.Words("kw.addons"),
                    .Value = Function() CommanderText.T("row.addons.ownerOnly.text")
                }
            }
        }

        Dim manageGroup As New SettingGroup("addons-manage", CommanderText.T("grp.addons.manage")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New ActionSetting("addons-install", CommanderText.T("row.addons.install")) With {
                    .Description = CommanderText.T("row.addons.install.hint"),
                    .HelpAnchor = "addons-install",
                    .Keywords = SettingsTexts.Words("kw.addons"),
                    .EnabledWhen = Function() AddonPolicy.IsExternalAddonsAllowed(),
                    .DisabledReason = Function() If(AddonPolicy.IsExternalAddonsAllowed(), Nothing, AddonTexts.T("addon.storeBlocked")),
                    .Commands = {
                        New KitCommand("addon-install", CommanderText.T("addons.cmd.install"),
                                       Function(ctx)
                                           Dim path = PickManifestPath()
                                           If String.IsNullOrWhiteSpace(path) Then Return Task.CompletedTask
                                           Dim problem As String = Nothing
                                           Dim added = InstallFromPath(path, problem)
                                           If added IsNot Nothing Then
                                               ctx.Session?.Notify(String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.note.installed"), added.DisplayName), Tone.Ok)
                                           Else
                                               ctx.Session?.Notify(If(problem, AddonTexts.T("addon.failed")), Tone.Warning)
                                           End If
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function),
                        New KitCommand("addon-reload", CommanderText.T("addons.cmd.reload"),
                                       Function(ctx)
                                           AddonRegistry.ReloadStore()
                                           Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                       End Function)
                    }
                }
            }
        }

        Return New ListPage With {
            .List = AddonList(context),
            .Above = {policyGroup, manageGroup},
            .Subscribe = Function(redraw) New AddonWatch(context.Window.Invoke(), redraw)
        }
    End Function

    Private Shared Function PickManifestPath() As String
        If PickManifestOverride IsNot Nothing Then Return PickManifestOverride.Invoke()
        Dim dialog As New Microsoft.Win32.OpenFileDialog() With {
            .Title = CommanderText.T("row.addons.install"),
            .Filter = "addon.json|addon.json|*.json|*.json|*.*|*.*",
            .CheckFileExists = True
        }
        Return If(dialog.ShowDialog(CommanderSettings.Current) = True, dialog.FileName, Nothing)
    End Function

    Private Shared Function AddonList(context As SettingsContext) As ListSpec(Of AddonListItem)
        Dim load As Func(Of CancellationToken, Task(Of IReadOnlyList(Of AddonListItem))) =
            Function(ct) Task.FromResult(Of IReadOnlyList(Of AddonListItem))(BuildItems())
        Dim timeoutCmd As New KitCommand("timeout", CommanderText.T("addons.cmd.timeout"),
                                         Async Function(ctx)
                                             If ctx.Session Is Nothing OrElse ctx.SelectedKeys.Count <> 1 Then Return
                                             Dim target = BuildItems().FirstOrDefault(Function(x) String.Equals(x.Id, ctx.SelectedKeys(0), StringComparison.OrdinalIgnoreCase))
                                             If target Is Nothing Then Return
                                             Dim outcome = Await ctx.Session.ShowAsync(TimeoutDialog(target, New DraftValues()))
                                             If outcome.IsAffirmative Then
                                                 Dim fresh = BuildItems().FirstOrDefault(Function(x) String.Equals(x.Id, target.Id, StringComparison.OrdinalIgnoreCase))
                                                 Dim sec = If(fresh IsNot Nothing, fresh.TimeoutSeconds, target.TimeoutSeconds)
                                                 ctx.Session.Notify(String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.note.timeoutSaved"), target.Name, sec), Tone.Ok)
                                                 Await ctx.Session.RefreshAsync()
                                             End If
                                         End Function) With {.NeedsSelection = True, .SingleSelection = True}
        Dim removeCmd As New KitCommand("remove", CommanderText.T("addons.cmd.remove"),
                                        Function(ctx)
                                            If ctx.SelectedKeys.Count <> 1 Then Return Task.CompletedTask
                                            Dim id = ctx.SelectedKeys(0)
                                            If StarterColumnAddons.IsStarterId(id) Then
                                                ctx.Session?.Notify(CommanderText.T("addons.err.starterRemove"), Tone.Warning)
                                                Return Task.CompletedTask
                                            End If
                                            Dim existing = BuildItems().FirstOrDefault(Function(x) String.Equals(x.Id, id, StringComparison.OrdinalIgnoreCase))
                                            Dim name = If(existing IsNot Nothing, existing.Name, id)
                                            Dim problem As String = Nothing
                                            If RemoveAddon(id, problem) Then
                                                ctx.Session?.Notify(String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.note.removed"), name), Tone.Ok)
                                            Else
                                                ctx.Session?.Notify(If(problem, AddonTexts.T("addon.failed")), Tone.Warning)
                                            End If
                                            Return If(ctx.Session Is Nothing, Task.CompletedTask, ctx.Session.RefreshAsync())
                                        End Function) With {
            .NeedsSelection = True,
            .SingleSelection = True,
            .Confirm = Function(ctx)
                           Dim id = If(ctx.SelectedKeys.Count = 1, ctx.SelectedKeys(0), "")
                           Dim existing = BuildItems().FirstOrDefault(Function(x) String.Equals(x.Id, id, StringComparison.OrdinalIgnoreCase))
                           Dim name = If(existing IsNot Nothing, existing.Name, id)
                           Return New QuestionDialog("addon-remove", CommanderText.T("page.add-ons"),
                                                     String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.ask.remove"), name)) With {
                               .Answers = {
                                   New DialogAnswer("cancel", CommanderText.T("adv.cancel"), AnswerRole.Cancel) With {.IsDefault = True},
                                   New DialogAnswer("remove", CommanderText.T("addons.cmd.remove"), AnswerRole.Affirmative)
                               }
                           }
                       End Function
        }
        Return New ListSpec(Of AddonListItem)("addons-list", Function(e) e.Id, load) With {
            .Columns = {
                New ListColumn(Of AddonListItem)("name", CommanderText.T("addons.col.name"), Function(e) DisplayNameWithVersion(e)) With {.Required = True, .Weight = 2, .MinWidth = 150},
                New ListColumn(Of AddonListItem)("kinds", CommanderText.T("addons.col.kinds"), Function(e) e.KindsText) With {.Required = True, .Weight = 2, .MinWidth = 110},
                New ListColumn(Of AddonListItem)("timeout", CommanderText.T("addons.col.timeout"), Function(e) FormatTimeout(e.TimeoutSeconds)) With {.Required = True, .Weight = 1, .MinWidth = 75},
                New ListColumn(Of AddonListItem)("status", CommanderText.T("addons.col.status"), Function(e) e.StatusText) With {.Required = True, .Weight = 2, .MinWidth = 130}
            },
            .Checked = Function(e) e.Enabled,
            .SetChecked = Sub(e, v) ToggleFromList(e.Id, v),
            .CheckCaption = CommanderText.T("addons.col.on"),
            .Unsorted = Sub()
                        End Sub,
            .FilterText = Function(e) e.Name & " " & e.Id & " " & e.KindsText & " " & e.StatusText,
            .Filter = True,
            .Commands = {timeoutCmd, removeCmd},
            .DefaultCommand = "timeout"
        }
    End Function

    Friend Shared Function TimeoutDialog(item As AddonListItem, draft As DraftValues) As EditorDialog
        Dim row As New NumberSetting("timeout", CommanderText.T("addons.field.timeout")) With {
            .Description = String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.field.timeout.hint"),
                                         AddonManifest.MinTimeoutSeconds, AddonManifest.MaxTimeoutSeconds),
            .HelpAnchor = "addons-timeout",
            .Minimum = AddonManifest.MinTimeoutSeconds,
            .Maximum = AddonManifest.MaxTimeoutSeconds,
            .Increment = 1,
            .Read = Function() item.TimeoutSeconds,
            .Write = Sub(v)
                     End Sub,
            .DefaultValue = Function() AddonManifest.DefaultTimeoutSecondsValue
        }
        Dim save As Func(Of DraftValues, CancellationToken, Task(Of DraftResult)) =
            Function(values, ct)
                Dim problem As String = Nothing
                If Not SetAddonTimeout(item.Id, values.Get(Of Integer)("timeout"), problem) Then
                    Return Task.FromResult(DraftResult.Refused("timeout", If(problem, AddonTexts.T("addon.failed"))))
                End If
                Return Task.FromResult(DraftResult.Applied)
            End Function
        Dim title = String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.dlg.timeoutTitle"), item.Name)
        Dim body As New SettingGroup("body", "") With {
            .Collapsible = False,
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {row}
        }
        Return New EditorDialog("addon-timeout", title, {body}, save) With {
            .SaveCaption = CommanderText.T("ucmd.dlg.save"),
            .Draft = draft
        }
    End Function

    Friend Shared Function BuildItems() As List(Of AddonListItem)
        Dim items As New List(Of AddonListItem)()
        For Each starter In AddonRegistry.StarterStatuses()
            items.Add(ToListItem(starter, isStarter:=True))
        Next
        For Each rec In AddonRegistry.Installed()
            items.Add(ToListItem(rec, isStarter:=False))
        Next
        Return items
    End Function

    Private Shared Function ToListItem(rec As InstalledAddon, isStarter As Boolean) As AddonListItem
        Dim kinds = If(rec.Manifest IsNot Nothing AndAlso rec.Manifest.Kinds.Count > 0,
                       String.Join(", ", rec.Manifest.Kinds.Select(Function(k) KindText(k))),
                       If(isStarter, KindText(AddonKind.Column), ""))
        Dim status As String
        If rec.StoreBlocked Then
            status = CommanderText.T("addons.status.storeBlocked")
        ElseIf Not String.IsNullOrEmpty(rec.LoadProblem) Then
            status = String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.status.problem"), rec.LoadProblem)
        ElseIf Not rec.Enabled Then
            status = CommanderText.T("addons.status.disabled")
        ElseIf isStarter Then
            status = CommanderText.T("addons.status.starter")
        Else
            status = CommanderText.T("addons.status.ready")
        End If
        Return New AddonListItem() With {
            .Id = rec.Id,
            .Name = rec.DisplayName,
            .Version = If(rec.Manifest?.Version, ""),
            .KindsText = kinds,
            .Enabled = rec.Enabled,
            .TimeoutSeconds = rec.TimeoutSeconds,
            .IsStarter = isStarter,
            .StoreBlocked = rec.StoreBlocked,
            .LoadProblem = rec.LoadProblem,
            .ManifestPath = rec.ManifestPath,
            .StatusText = status
        }
    End Function

    Private Shared Function KindText(kind As String) As String
        Select Case If(kind, "").Trim().ToLowerInvariant()
            Case AddonKind.Place : Return CommanderText.T("addons.kind.place")
            Case AddonKind.Column : Return CommanderText.T("addons.kind.column")
            Case AddonKind.Viewer : Return CommanderText.T("addons.kind.viewer")
            Case AddonKind.Action : Return CommanderText.T("addons.kind.action")
            Case Else : Return kind
        End Select
    End Function

    Private Shared Function DisplayNameWithVersion(item As AddonListItem) As String
        If String.IsNullOrEmpty(item.Version) Then Return item.Name
        Return item.Name & " (" & item.Version & ")"
    End Function

    Private Shared Function FormatTimeout(seconds As Integer) As String
        Return String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.timeout.seconds"), seconds)
    End Function

    Private Shared Sub ToggleFromList(id As String, enabled As Boolean)
        Dim problem As String = Nothing
        SetAddonEnabled(id, enabled, problem)
    End Sub

    Friend Shared Function InstallFromPath(pathOrFolder As String, ByRef problem As String,
                                           Optional replace As Boolean = False) As InstalledAddon
        Return AddonRegistry.Install(pathOrFolder, problem, replace)
    End Function

    Friend Shared Function SetAddonEnabled(id As String, enabled As Boolean, ByRef problem As String) As Boolean
        Return AddonRegistry.SetEnabled(id, enabled, problem)
    End Function

    Friend Shared Function SetAddonTimeout(id As String, timeoutSeconds As Integer, ByRef problem As String) As Boolean
        If timeoutSeconds < AddonManifest.MinTimeoutSeconds OrElse timeoutSeconds > AddonManifest.MaxTimeoutSeconds Then
            problem = String.Format(CultureInfo.CurrentCulture, CommanderText.T("addons.err.timeoutRange"),
                                    AddonManifest.MinTimeoutSeconds, AddonManifest.MaxTimeoutSeconds)
            Return False
        End If
        Return AddonRegistry.SetTimeout(id, timeoutSeconds, problem)
    End Function

    Friend Shared Function RemoveAddon(id As String, ByRef problem As String) As Boolean
        If StarterColumnAddons.IsStarterId(id) Then
            problem = CommanderText.T("addons.err.starterRemove")
            Return False
        End If
        Return AddonRegistry.Remove(id, problem)
    End Function

End Class

' Refreshes the Add-ons page when AddonRegistry changes outside the current command.
Friend NotInheritable Class AddonWatch
    Implements IDisposable

    Private ReadOnly _window As CommanderWindow
    Private ReadOnly _redraw As Action

    Public Sub New(window As CommanderWindow, redraw As Action)
        _window = window
        _redraw = redraw
        AddHandler AddonRegistry.Changed, AddressOf OnChanged
    End Sub

    Private Sub OnChanged(sender As Object, e As EventArgs)
        _window.Dispatcher.BeginInvoke(_redraw)
    End Sub

    Public Sub Dispose() Implements IDisposable.Dispose
        RemoveHandler AddonRegistry.Changed, AddressOf OnChanged
    End Sub
End Class
