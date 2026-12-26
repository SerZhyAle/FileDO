Option Strict On
Option Explicit On
Option Infer On

Imports System.Threading.Tasks
Imports Sza.UiKit.Model

' Look > Thumbnails (FILEDO-0718): tile size, captions under each picture, cache size limit and
' location, "Empty the cache" button showing freed size, and auto-switch folder to thumbnails rule.
Public NotInheritable Class SettingsPageThumbnails

    Public Const KeyTileSize As String = "thumbnails.tileSize"
    Public Const KeyCaptions As String = "thumbnails.captions"
    Public Const KeyCacheLimitMb As String = "thumbnails.cacheLimitMb"
    Public Const KeyCacheFolder As String = "thumbnails.cacheFolder"
    Public Const KeyAutoSwitch As String = "thumbnails.autoSwitch"
    Public Const DefaultLimitMb As Integer = 256
    Public Const MinLimitMb As Integer = 16
    Public Const MaxLimitMb As Integer = 4096

    Public Shared Function Build(context As SettingsContext) As SettingsPage
        Dim tiles As New SettingGroup("thumb-tiles", CommanderText.T("grp.thumb.tiles")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New NumberSetting("thumb-size", CommanderText.T("row.thumb.size")) With {
                    .Description = CommanderText.T("row.thumb.size.hint"),
                    .HelpAnchor = "thumb-size",
                    .Keywords = SettingsTexts.Words("kw.thumb"),
                    .Minimum = 64,
                    .Maximum = 256,
                    .Increment = 16,
                    .Read = Function() CInt(context.Window.Invoke().Store.SharedPart.GetNumber(KeyTileSize, 128)),
                    .Write = Sub(v) context.Window.Invoke().SetPanelNumber(KeyTileSize, Math.Clamp(v, 64, 256)),
                    .DefaultValue = Function() 128
                },
                New BoolSetting("thumb-captions", CommanderText.T("row.thumb.captions")) With {
                    .Description = CommanderText.T("row.thumb.captions.hint"),
                    .HelpAnchor = "thumb-captions",
                    .Keywords = SettingsTexts.Words("kw.thumb"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyCaptions, True),
                    .Write = Sub(v) context.Window.Invoke().SetPanelFlag(KeyCaptions, v),
                    .DefaultValue = Function() True
                }
            }
        }

        Dim cache As New SettingGroup("thumb-cache", CommanderText.T("grp.thumb.cache")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New NumberSetting("thumb-cache-limit", CommanderText.T("row.thumb.cacheLimit")) With {
                    .Description = CommanderText.T("row.thumb.cacheLimit.hint"),
                    .HelpAnchor = "thumb-cache-limit",
                    .Keywords = SettingsTexts.Words("kw.thumb"),
                    .Minimum = MinLimitMb,
                    .Maximum = MaxLimitMb,
                    .Increment = 32,
                    .Read = Function() CInt(context.Window.Invoke().Store.PcPart.GetNumber(KeyCacheLimitMb, DefaultLimitMb)),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 w.Store.PcPart.SetNumber(KeyCacheLimitMb, Math.Clamp(v, MinLimitMb, MaxLimitMb))
                                 w.Store.PcPart.Save()
                                 w.ApplyThumbnailCacheSettings()
                             End Sub,
                    .DefaultValue = Function() DefaultLimitMb
                },
                New PathSetting("thumb-cache-folder", CommanderText.T("row.thumb.cacheFolder")) With {
                    .Description = CommanderText.T("row.thumb.cacheFolder.hint"),
                    .HelpAnchor = "thumb-cache-folder",
                    .Keywords = SettingsTexts.Words("kw.thumb"),
                    .PathKind = PathKind.Folder,
                    .MustExist = False,
                    .Read = Function() context.Window.Invoke().Store.PcPart.GetString(KeyCacheFolder, DefaultCacheFolder()),
                    .Write = Sub(v)
                                 Dim w = context.Window.Invoke()
                                 Dim nextPath = If(v, "").Trim()
                                 If nextPath.Length = 0 Then nextPath = DefaultCacheFolder()
                                 w.Store.PcPart.SetString(KeyCacheFolder, nextPath)
                                 w.Store.PcPart.Save()
                                 w.ApplyThumbnailCacheSettings()
                             End Sub,
                    .DefaultValue = Function() DefaultCacheFolder()
                },
                New ActionSetting("thumb-empty-cache", CommanderText.T("row.thumb.emptyCache")) With {
                    .Description = CommanderText.T("row.thumb.emptyCache.hint"),
                    .HelpAnchor = "thumb-empty-cache",
                    .Keywords = SettingsTexts.Words("kw.thumb"),
                    .Commands = {
                        New KitCommand("thumb-empty-cache-run", CommanderText.T("row.thumb.emptyCache"),
                                       Async Function(ctx)
                                           Dim pictures = context.Window.Invoke().ThumbnailsCache
                                           Dim freed = Await Task.Run(Function() pictures.ClearCache())
                                           ctx.Session?.Notify(String.Format(CommanderText.T("row.thumb.emptyCache.done"), FormatBytes(freed)), Tone.Ok)
                                       End Function)
                    }
                }
            }
        }

        Dim autoGrp As New SettingGroup("thumb-auto", CommanderText.T("grp.thumb.auto")) With {
            .InitiallyOpen = True,
            .Flow = GroupFlow.OneColumn,
            .Rows = {
                New BoolSetting("thumb-auto-switch", CommanderText.T("row.thumb.autoSwitch")) With {
                    .Description = CommanderText.T("row.thumb.autoSwitch.hint"),
                    .HelpAnchor = "thumb-auto-switch",
                    .Keywords = SettingsTexts.Words("kw.thumb"),
                    .Read = Function() context.Window.Invoke().Store.SharedPart.GetFlag(KeyAutoSwitch, False),
                    .Write = Sub(v) context.Window.Invoke().SetPanelFlag(KeyAutoSwitch, v),
                    .DefaultValue = Function() False
                }
            }
        }

        Return New SettingsPage With {.Groups = {tiles, cache, autoGrp}}
    End Function

    Public Shared Function DefaultCacheFolder() As String
        Return ThumbnailCache.DefaultCacheFolder()
    End Function

    Private Shared Function FormatBytes(bytes As Long) As String
        If bytes < 1024 Then Return bytes & " B"
        If bytes < 1024 * 1024 Then Return Math.Round(bytes / 1024.0, 1) & " KB"
        Return Math.Round(bytes / (1024.0 * 1024.0), 1) & " MB"
    End Function

End Class
