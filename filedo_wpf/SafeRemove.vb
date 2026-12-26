Option Strict On
Option Explicit On
Option Infer On

Imports System.Diagnostics
Imports System.IO
Imports System.Runtime.InteropServices
Imports System.Text
Imports System.Text.Json
Imports System.Threading.Tasks
Imports System.Windows
Imports System.Windows.Controls
Imports Microsoft.Win32.SafeHandles

' "Safely remove" (FILEDO-1067), shared by the FileDO window and Commander: which drives may be taken out,
' one run of "filedo eject" and its answer in plain words. FileDO's command line does the work and every
' safety check; nothing here forces a drive away or closes a program.
Public Module SafeRemove

    Friend Const BusIscsi As Integer = 9

    Public NotInheritable Class Outcome
        Public Property Removed As Boolean
        Public Property Text As String = ""
    End Class

    <DllImport("kernel32.dll", CharSet:=CharSet.Unicode, SetLastError:=True)>
    Private Function CreateFileW(name As String, access As UInteger, share As UInteger, security As IntPtr,
                                 creation As UInteger, flags As UInteger, template As IntPtr) As SafeFileHandle
    End Function

    <DllImport("kernel32.dll", SetLastError:=True)>
    Private Function DeviceIoControl(device As SafeFileHandle, code As UInteger, input As Byte(), inputSize As Integer,
                                     output As Byte(), outputSize As Integer, ByRef returned As Integer, overlapped As IntPtr) As Boolean
    End Function

    ' The bus of the disk behind a drive letter; -1 when Windows does not say. Needs no administrator rights.
    Public Function BusOf(root As String) As Integer
        If String.IsNullOrEmpty(root) OrElse root.Length < 2 OrElse root(1) <> ":"c Then Return -1
        Try
            Using handle = CreateFileW("\\.\" & root.Substring(0, 2), 0UI, 3UI, IntPtr.Zero, 3UI, 0UI, IntPtr.Zero)
                If handle.IsInvalid Then Return -1
                Dim query(11) As Byte ' IOCTL_STORAGE_QUERY_PROPERTY, StorageDeviceProperty
                Dim answer(511) As Byte
                Dim returned = 0
                If Not DeviceIoControl(handle, &H2D1400UI, query, query.Length, answer, answer.Length, returned, IntPtr.Zero) OrElse
                   returned < 32 Then Return -1
                Return BitConverter.ToInt32(answer, 28)
            End Using
        Catch
            Return -1
        End Try
    End Function

    ' A removable drive, or an external disk (USB, FireWire, SD, MMC); never the drive of Windows.
    Public Function CanEject(root As String) As Boolean
        If String.IsNullOrEmpty(root) Then Return False
        Dim system = If(Environment.GetEnvironmentVariable("SystemDrive"), "C:")
        If root.TrimEnd("\"c).Equals(system, StringComparison.OrdinalIgnoreCase) Then Return False
        Try
            Select Case New DriveInfo(root).DriveType
                Case DriveType.Removable
                    Return True
                Case DriveType.Fixed
                    Dim bus = BusOf(root)
                    Return bus = 4 OrElse bus = 7 OrElse bus = 12 OrElse bus = 13
            End Select
        Catch
        End Try
        Return False
    End Function

    ' en, ru, uk, de, fr
    Private ReadOnly Words As New Dictionary(Of String, String()) From {
        {"button", {"Safely remove", "Безопасно извлечь", "Безпечно вийняти", "Sicher entfernen", "Retirer en toute sécurité"}},
        {"unmount", {"Unmount cleanly", "Корректно отключить", "Коректно відключити", "Sauber trennen", "Démonter proprement"}},
        {"retry", {"Retry", "Повторить", "Повторити", "Wiederholen", "Réessayer"}},
        {"removing", {"Removing drive {0}..", "Извлечение диска {0}..", "Виймання диска {0}..", "Laufwerk {0} wird entfernt..", "Retrait du lecteur {0}.."}},
        {"removed", {"Drive {0} is removed; it is safe to unplug it now.", "Диск {0} извлечён; теперь его можно отсоединить.",
                     "Диск {0} вийнято; тепер його можна від'єднати.", "Laufwerk {0} wurde entfernt; es kann jetzt abgezogen werden.",
                     "Le lecteur {0} est retiré ; vous pouvez le débrancher."}},
        {"held", {"Drive {0} is still in use by: {1}. Close it and try again.", "Диск {0} занят: {1}. Закройте программу и повторите.",
                  "Диск {0} зайнятий: {1}. Закрийте програму та повторіть.", "Laufwerk {0} wird noch benutzt von: {1}. Schließen Sie es und versuchen Sie es erneut.",
                  "Le lecteur {0} est encore utilisé par : {1}. Fermez-le et réessayez."}},
        {"busy", {"Drive {0} is still in use. Close the windows and programs that use it and try again.",
                  "Диск {0} занят. Закройте окна и программы, которые им пользуются, и повторите.",
                  "Диск {0} зайнятий. Закрийте вікна та програми, які ним користуються, і повторіть.",
                  "Laufwerk {0} wird noch benutzt. Schließen Sie die Fenster und Programme darauf und versuchen Sie es erneut.",
                  "Le lecteur {0} est encore utilisé. Fermez les fenêtres et programmes qui s'en servent et réessayez."}},
        {"job", {"A FileDO job is still working on drive {0}: {1}. Wait for its end or stop it, then try again.",
                 "Задание FileDO ещё работает с диском {0}: {1}. Дождитесь конца или остановите его и повторите.",
                 "Завдання FileDO ще працює з диском {0}: {1}. Дочекайтеся кінця або зупиніть його та повторіть.",
                 "Ein FileDO-Auftrag arbeitet noch mit Laufwerk {0}: {1}. Warten Sie das Ende ab oder stoppen Sie ihn und versuchen Sie es erneut.",
                 "Une tâche FileDO travaille encore sur le lecteur {0} : {1}. Attendez sa fin ou arrêtez-la, puis réessayez."}},
        {"failed", {"Drive {0} was not removed, do not unplug it yet. Try the ""Safely remove hardware"" icon by the clock. {1}",
                    "Диск {0} не извлечён, пока не отсоединяйте его. Попробуйте значок «Безопасное извлечение устройств» у часов. {1}",
                    "Диск {0} не вийнято, поки не від'єднуйте його. Спробуйте значок «Безпечне видалення пристроїв» біля годинника. {1}",
                    "Laufwerk {0} wurde nicht entfernt, noch nicht abziehen. Nutzen Sie das Symbol ""Hardware sicher entfernen"" neben der Uhr. {1}",
                    "Le lecteur {0} n'a pas été retiré, ne le débranchez pas. Essayez l'icône « Retirer le périphérique en toute sécurité » près de l'horloge. {1}"}}
    }

    Public Function T(lang As String, key As String, ParamArray args As Object()) As String
        Dim at = Math.Max(0, Array.IndexOf({"en", "ru", "uk", "de", "fr"}, lang))
        Dim text = Words(key)(at)
        Return If(args Is Nothing OrElse args.Length = 0, text, String.Format(text, args))
    End Function

    ' The answer of "filedo eject --json" in the person's words.
    Public Function Explain(letter As String, exitCode As Integer, output As String, lang As String) As Outcome
        If exitCode = 0 Then Return New Outcome With {.Removed = True, .Text = T(lang, "removed", letter)}
        Dim message = ""
        Try
            Using doc = JsonDocument.Parse(output.Substring(output.IndexOf("{"c)))
                Dim found As JsonElement
                If doc.RootElement.TryGetProperty("message", found) Then message = If(found.GetString(), "")
                Dim data As JsonElement
                If doc.RootElement.TryGetProperty("data", data) AndAlso data.ValueKind = JsonValueKind.Object Then
                    Dim list As JsonElement
                    If data.TryGetProperty("jobs", list) AndAlso list.ValueKind = JsonValueKind.Array AndAlso list.GetArrayLength() > 0 Then
                        Return New Outcome With {.Text = T(lang, "job", letter, list(0).GetProperty("commandLine").GetString())}
                    End If
                    If data.TryGetProperty("holders", list) AndAlso list.ValueKind = JsonValueKind.Array Then
                        Dim names = list.EnumerateArray().Select(Function(h) h.GetProperty("name").GetString()).Distinct().ToList()
                        Return New Outcome With {.Text = If(names.Count = 0, T(lang, "busy", letter), T(lang, "held", letter, String.Join(", ", names)))}
                    End If
                End If
            End Using
        Catch
        End Try
        Return New Outcome With {.Text = T(lang, "failed", letter, message).Trim()}
    End Function

    ' Blocks until FileDO ends: call it off the window's thread.
    Public Function Run(cli As String, letter As String, lang As String) As Outcome
        If String.IsNullOrEmpty(cli) Then Return New Outcome With {.Text = T(lang, "failed", letter, "filedo.exe").Trim()}
        Try
            ' It must not stand on the drive it lets go, so it starts in the system folder.
            Dim info As New ProcessStartInfo(cli) With {.UseShellExecute = False, .CreateNoWindow = True,
                .RedirectStandardOutput = True, .StandardOutputEncoding = New UTF8Encoding(False),
                .WorkingDirectory = Environment.SystemDirectory}
            For Each a In {"eject", letter, "--json", "nohist"}
                info.ArgumentList.Add(a)
            Next
            Using p = Process.Start(info)
                Dim output = p.StandardOutput.ReadToEndAsync()
                ' FileDO bounds the request to Windows itself; the rest is the search for the holders.
                If Not p.WaitForExit(120000) Then
                    p.Kill(True)
                    Return New Outcome With {.Text = T(lang, "failed", letter, "").Trim()}
                End If
                Return Explain(letter, p.ExitCode, output.Result, lang)
            End Using
        Catch ex As Exception
            ' What fails here is starting FileDO or reading its answer: name the program, not the raw text.
            Trace.WriteLine("filedo eject: " & ex.ToString())
            Return New Outcome With {.Text = T(lang, "failed", letter, "filedo.exe").Trim()}
        End Try
    End Function
End Module
