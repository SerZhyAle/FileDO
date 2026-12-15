Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.Windows

' Every address this program can send a user to, in one place.
' Pure WPF port of filedo_win_vb/Links.vb.
Public Module Links

    Public Const FMSInstall As String = "https://serzhyale.github.io/FastMediaSorter_Lite/"

    ' Author identity for the About block (ABOUT-PAGE 1.1 rule 3: Latin name, no handle, no e-mail).
    Public Const AuthorName As String = "Serhii Zhyhunenko"

    Public Const Site As String = "https://serzhyale.github.io/FileDO/"
    Public Const GitHub As String = "https://github.com/SerZhyAle/FileDO"
    Public Const Issues As String = "https://github.com/SerZhyAle/FileDO/issues"
    Public Const Privacy As String = "https://serzhyale.github.io/FileDO/privacy.html"
    Public Const Guides As String = "https://serzhyale.github.io/FileDO/guides/"
    Public Const DiskGuide As String = "https://serzhyale.github.io/FileDO/guides/virtual-disks.html"
    Public Const ShareGuide As String = "https://serzhyale.github.io/FileDO/guides/fms-sharing.html"
    Public Const Readme As String = "https://github.com/SerZhyAle/FileDO#readme"
    Public Const Portfolio As String = "https://sza.od.ua"

    Public Const License As String = "https://github.com/SerZhyAle/FileDO/blob/main/LICENSE"
    Public Const Releases As String = "https://github.com/SerZhyAle/FileDO/releases"
    Public Const Topics As String = "https://serzhyale.github.io/FileDO/guides/topics.html"
    Public Const Support As String = "https://serzhyale.github.io/FileDO/guides/support.html"

    Public ReadOnly GuideByRail As New Dictionary(Of String, String)(StringComparer.Ordinal) From {
        {"rail_job_capacity", "https://serzhyale.github.io/FileDO/guides/check-storage.html"},
        {"rail_job_speed", "https://serzhyale.github.io/FileDO/guides/check-storage.html"},
        {"rail_job_info", "https://serzhyale.github.io/FileDO/guides/check-storage.html"},
        {"rail_job_inspect", "https://serzhyale.github.io/FileDO/guides/files-and-copies.html"},
        {"rail_job_damaged", "https://serzhyale.github.io/FileDO/guides/check-storage.html"},
        {"rail_job_probe", "https://serzhyale.github.io/FileDO/guides/check-storage.html"},
        {"rail_job_duplicates", "https://serzhyale.github.io/FileDO/guides/files-and-copies.html"},
        {"rail_job_compare", "https://serzhyale.github.io/FileDO/guides/files-and-copies.html"},
        {"rail_job_copy", "https://serzhyale.github.io/FileDO/guides/files-and-copies.html"},
        {"rail_job_clean", "https://serzhyale.github.io/FileDO/guides/erase.html"},
        {"rail_job_fill", "https://serzhyale.github.io/FileDO/guides/erase.html"},
        {"rail_job_wipe", "https://serzhyale.github.io/FileDO/guides/erase.html"},
        {"rail_job_secure", "https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html"},
        {"rail_job_unsecure", "https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html"},
        {"rail_job_reveal", "https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html"},
        {"rail_job_backup", "https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html#backup"},
        {"rail_job_restore", "https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html#backup"},
        {"rail_job_backup_verify", "https://serzhyale.github.io/FileDO/guides/fd-sec-containers.html#backup"},
        {"rail_job_vd_list", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html"},
        {"rail_job_vd_new", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#create"},
        {"rail_job_vd_mount", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#create"},
        {"rail_job_vd_unmount", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#create"},
        {"rail_job_vd_save", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#create"},
        {"rail_job_vd_info", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#read"},
        {"rail_job_vd_verify", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#read"},
        {"rail_job_vd_export", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#read"},
        {"rail_job_vd_compact", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#change"},
        {"rail_job_vd_grow", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#change"},
        {"rail_job_vd_format", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#change"},
        {"rail_job_vd_seal", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#change"},
        {"rail_job_vd_clone", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#change"},
        {"rail_job_vd_destroy", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#change"},
        {"rail_job_vd_pass", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#protection"},
        {"rail_job_vd_auto", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#autostart"},
        {"rail_job_vd_add", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#manager"},
        {"rail_job_vd_manager", "https://serzhyale.github.io/FileDO/guides/virtual-disks.html#manager"},
        {"rail_job_command", "https://serzhyale.github.io/FileDO/guides/gui-command-builder.html"}
    }

    Public Function GuideAddress(englishAddress As String, Optional language As String = Nothing) As String
        Dim guideBase = Site & "guides/"
        If englishAddress Is Nothing OrElse Not englishAddress.StartsWith(guideBase, StringComparison.Ordinal) Then Return englishAddress
        Dim lang = If(language, ShellSettings.Language())
        Dim hash = englishAddress.IndexOf("#"c)
        Dim page = If(hash < 0, englishAddress, englishAddress.Substring(0, hash))
        Dim anchor = If(hash < 0, "", englishAddress.Substring(hash))
        Select Case lang
            Case "de", "fr"
                Return Site & lang & "/guides/" & page.Substring(guideBase.Length) & anchor
            Case "ru"
                Return page & "?lang=ru" & anchor
            Case "uk"
                Return page & "?lang=uk" & anchor
            Case Else
                Return page & "?lang=en" & anchor
        End Select
    End Function

    Public ReadOnly Related As String()() = {
        New String() {FMSInstall, "help_rel_fms_title", "help_rel_fms_note"}
    }

    Public Sub Open(ownerHandle As IntPtr, target As String)
        If String.IsNullOrWhiteSpace(target) Then Return
        Try
            Process.Start(New ProcessStartInfo() With {.FileName = target, .UseShellExecute = True})
        Catch ex As Exception
            ShellLog.Write("open link " & target, ex)
            If WpfShellDialogs.Problem(ownerHandle,
                                      Localization.Format(Localization.T("shell_link_failed"), target, Problems.Cause(ex)),
                                      Localization.T("shell_btn_copy_address"),
                                      offerLogs:=True,
                                      actionGlyph:="action.copy") Then
                Try
                    Clipboard.SetText(target)
                Catch clipEx As Exception
                    ShellLog.Write("copy link address", clipEx)
                End Try
            End If
        End Try
    End Sub

End Module
