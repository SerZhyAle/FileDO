Option Strict On
Option Explicit On
Option Infer On

Imports System.IO
Imports Sza.UiKit.Host
Imports Sza.UiKit.Model
Imports Sza.UiKit.Probe
Imports Sza.UiKit.Shell

' `--capture-screens <folder>` / `screens capture --out <folder>` (DOC-EXTERNAL-QUALITY rule 6).
Public Module Capture

    Private ReadOnly SiteLanguages As String()() = {
        New String() {"en", "en"},
        New String() {"ru", "ru"},
        New String() {"uk", "ua"},
        New String() {"de", "de"},
        New String() {"fr", "fr"}
    }

    Private ReadOnly Pages As String()() = {
        New String() {"rail_job_info", "target-info", "C:\"},
        New String() {"rail_job_command", "command", ""},
        New String() {"rail_job_settings", "settings", ""}
    }

    Private ReadOnly DiskPages As String() = {
        "disk-manager", "disk-help", "disk-welcome", "disk-autostart", "disk-settings", "disk-share"
    }

    Public Function Run(folder As String) As Integer
        Dim failed = False
        Dim savedValues = ShellSettings.ValuesForTest
        Dim savedLang = ShellSettings.LanguageOverride
        Dim savedDemo = HistoryPageSpec.DemoRowsForCapture
        Dim savedReads = DiskManagerController.SuppressReadsForTest
        Dim savedWelcome = DiskManagerController.SuppressWelcomeForTest
        Dim savedSnap = DiskManagerController.SyntheticSnapshotForTest
        Dim savedDisks = DiskManagerController.SyntheticDisksForTest

        ShellSettings.ValuesForTest = New Dictionary(Of String, Object)()
        HistoryPageSpec.DemoRowsForCapture = HistoryPageSpec.SyntheticDemoRows()
        DiskManagerController.SuppressReadsForTest = True
        DiskManagerController.SuppressWelcomeForTest = True

        Dim host As FileDoKitHost = Nothing
        Dim ownsHost = False
        Try
            Directory.CreateDirectory(folder)
            Dim problem = ""
            Dim synthSnap = DiskSnapshot.Parse(SampleSnapshotLine(), problem)
            DiskManagerController.SyntheticSnapshotForTest = synthSnap
            DiskManagerController.SyntheticDisksForTest = New VdDisksDoc()

            Dim jobCtrl As New JobSessionController()
            FileDoKitHost.EnsureKitSession(host, ownsHost, jobCtrl, Nothing)
            Dim savedTheme = host.ThemeOverride
            Try
                host.ThemeOverride = "dark"
                Dim dmCtrl As New DiskManagerController(host)
                Dim shellSpec = ShellWindowSpec.CreateWindowSpec(host, jobCtrl)
                Dim dmSpec = DiskManagerWindowSpec.CreateWindowSpec(host, dmCtrl)
                Dim dsSpec = DiskSettingsWindowSpec.CreateWindowSpec(host)

            For Each lang In SiteLanguages
                ShellSettings.LanguageOverride = lang(0)
                Localization.ResetShellDict()
                Dim dict = Localization.GetDict(lang(0))

                For Each page In Pages
                    Dim file = Path.Combine(folder, "gui-" & page(1) & "-" & lang(1) & ".png")
                    Try
                        jobCtrl.PendingJobTarget = If(String.IsNullOrEmpty(page(2)), Nothing, page(2))
                        Dim scene As New ProbeScene() With {
                            .Language = lang(0),
                            .Theme = "dark",
                            .Profile = KitProfile.Compact,
                            .ScalePercent = 100,
                            .SetId = "unpackaged",
                            .Size = "1180x760"
                        }
                        PageRenderer.SavePng(shellSpec, page(0), scene, host, file)
                        Console.WriteLine(file)
                    Catch ex As Exception
                        failed = True
                        ShellLog.Write("capture " & file, ex)
                        Console.Error.WriteLine("capture failed: " & file & " (" & ex.GetType().Name & ", see the shell log)")
                    Finally
                        jobCtrl.PendingJobTarget = Nothing
                    End Try
                Next

                For Each dpage In DiskPages
                    Dim file = Path.Combine(folder, "gui-" & dpage & "-" & lang(1) & ".png")
                    Try
                        CaptureDisk(dpage, lang(0), dict, synthSnap, host, dmSpec, dsSpec, file)
                        Console.WriteLine(file)
                    Catch ex As Exception
                        failed = True
                        ShellLog.Write("capture " & file, ex)
                        Console.Error.WriteLine("capture failed: " & file & " (" & ex.GetType().Name & ", see the shell log)")
                    End Try
                Next
            Next
            Finally
                host.ThemeOverride = savedTheme
            End Try
        Catch ex As Exception
            failed = True
            ShellLog.Write("capture-screens", ex)
            Console.Error.WriteLine("capture failed (" & ex.GetType().Name & ", see the shell log)")
        Finally
            If ownsHost Then host?.Dispose()
            ShellSettings.LanguageOverride = savedLang
            Localization.ResetShellDict()
            ShellSettings.ValuesForTest = savedValues
            HistoryPageSpec.DemoRowsForCapture = savedDemo
            DiskManagerController.SuppressReadsForTest = savedReads
            DiskManagerController.SuppressWelcomeForTest = savedWelcome
            DiskManagerController.SyntheticSnapshotForTest = savedSnap
            DiskManagerController.SyntheticDisksForTest = savedDisks
        End Try
        Return If(failed, 1, 0)
    End Function

    Private Sub CaptureDisk(kind As String, lang As String, dict As Dictionary(Of String, String),
                            synthSnap As DiskSnapshot, host As FileDoKitHost,
                            dmSpec As WindowSpec, dsSpec As WindowSpec, file As String)
        Dim scene As New ProbeScene() With {
            .Language = lang,
            .Theme = "dark",
            .Profile = KitProfile.Compact,
            .ScalePercent = 100,
            .SetId = "unpackaged",
            .State = "default"
        }
        Select Case kind
            Case "disk-manager"
                scene.Size = "1100x640"
                PageRenderer.SavePng(dmSpec, "disk-manager", scene, host, file)
            Case "disk-settings"
                PageRenderer.SavePng(dsSpec, "rail_job_settings", scene, host, file)
            Case "disk-help"
                Dim spec = DiskPageDialogs.BuildHelpDialog(dict, False, IntPtr.Zero)
                PageRenderer.SaveDialogPng(spec, scene, host, file)
            Case "disk-welcome"
                Dim spec = DiskPageDialogs.BuildWelcomeDialog(dict, False)
                PageRenderer.SaveDialogPng(spec, scene, host, file)
            Case "disk-autostart"
                Dim shown As String() = {"scratch", "work", "secrets", "archive"}
                Dim records = synthSnap.Disks.Where(Function(d) d.Registered AndAlso Not d.IsImage AndAlso shown.Contains(d.Name)).ToList()
                Dim guard As New DiskGuardState() With {
                    .Installed = True,
                    .Running = True,
                    .Ended = "session",
                    .LastRun = New DateTimeOffset(2026, 9, 29, 22, 41, 0, TimeSpan.FromHours(2))
                }
                guard.Containers.Add(New DiskGuardRunRow() With {.Name = "scratch", .Action = "save", .Outcome = "saved", .BytesSaved = 188743680L})
                guard.Containers.Add(New DiskGuardRunRow() With {.Name = "scratch", .Action = "unmount", .Outcome = "unmounted"})
                guard.Containers.Add(New DiskGuardRunRow() With {.Name = "work", .Action = "unmount", .Outcome = "unmounted"})
                Dim spec = DiskPageDialogs.BuildAutostartDialog(dict, IntPtr.Zero,
                                                                Function() records,
                                                                Function() guard,
                                                                Nothing, Nothing)
                PageRenderer.SaveDialogPng(spec, scene, host, file)
            Case Else
                Dim r As New DiskRecord() With {
                    .Name = "work",
                    .Path = "C:\FileDO\work.fdd",
                    .ContainerId = "sample-work",
                    .Registered = True,
                    .Profile = "plain",
                    .Protection = DiskProtection.Obfuscated,
                    .Letter = "X:",
                    .ServerAlive = True,
                    .AutoMount = True
                }
                Dim spec = DiskSmallDialogs.BuildShareDialog(dict, r)
                PageRenderer.SaveDialogPng(spec, scene, host, file)
        End Select
    End Sub

    Public Function SampleSnapshotLine() As String
        Const t As String = "2026-09-30T09:12:40+02:00"
        Dim disks As New List(Of String)()
        disks.Add("{""kind"":""image"",""letter"":""I:"",""mounted_at"":""" & t & """,""path"":""D:\\ISO\\install.iso""}")
        disks.Add(SampleDisk("scratch", "D:\\Disks\\scratch.fdd", "ram", "obfuscated", 4294967296L, "R:", False, True, t, False, 188743680L))
        disks.Add(SampleDisk("old", "D:\\Disks\\old.fdd", "plain", "obfuscated", 10737418240L, "S:", False, False, t, False, -1L))
        disks.Add(SampleDisk("work", "D:\\Disks\\work.fdd", "plain", "obfuscated", 21474836480L, "W:", False, True, t, False, -1L))
        disks.Add(SampleDisk("secrets", "D:\\Vaults\\secrets.fdd", "vault", "encrypted", 5368709120L, "X:", True, True, "2026-09-30T09:15:02+02:00", False, -1L))
        disks.Add(SampleDisk("archive", "D:\\Disks\\archive.fdd", "fast", "obfuscated", 2147483648L, "", False, False, "", True, -1L))
        disks.Add("{""kind"":""container"",""name"":""backup"",""path"":""E:\\Backup\\backup.fdd"",""container_id"":""6b0a"",""registered"":true," &
                  """file"":""missing"",""profile"":""plain"",""protection"":"""",""logical_size"":53687091200,""clean"":null,""last_good_save"":null,""auto"":false,""mount"":null}")
        Return "{""schema"":""filedo.vd-status"",""version"":1,""at"":""" & t & """,""packaged"":false," &
               """transport"":{""ready"":true,""initiator_service"":""running"",""reason"":""""},""disks"":[" & String.Join(",", disks.ToArray()) & "]}"
    End Function

    Private Function SampleDisk(name As String, path As String, profile As String, protection As String, size As Long, letter As String,
                                readOnly_ As Boolean, alive As Boolean, mountedAt As String, auto As Boolean, dirty As Long) As String
        Dim mount = "null"
        If letter <> "" Then
            Dim ram = If(dirty >= 0, "{""dirty_bytes"":" & dirty.ToString() & ",""saving"":false,""last_good_save"":""2026-09-30T09:40:00+02:00""}", "null")
            mount = "{""letter"":""" & letter & """,""read_only"":" & readOnly_.ToString().ToLowerInvariant() & ",""mounted_at"":""" & mountedAt &
                    """,""server_alive"":" & alive.ToString().ToLowerInvariant() & ",""ram"":" & ram & "}"
        End If
        Return "{""kind"":""container"",""name"":""" & name & """,""path"":""" & path & """,""container_id"":""" & name & "-id"",""registered"":true," &
               """file"":""ok"",""profile"":""" & profile & """,""protection"":""" & protection & """,""logical_size"":" & size.ToString() &
               ",""clean"":true,""last_good_save"":""2026-09-29T21:10:00+02:00"",""auto"":" & auto.ToString().ToLowerInvariant() & ",""mount"":" & mount & "}"
    End Function

End Module
