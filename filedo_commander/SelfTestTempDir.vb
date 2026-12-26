Option Strict On
Option Explicit On
Option Infer On

Imports System.Text.Json.Nodes

' The TEMP folder window's model and refusal sentences (FILEDO-1298) on recorded engine answers; nothing
' is run and no value is written. Also run alone by tests/check-commander-tempdir.ps1.
Friend Module SelfTestTempDir

    Private Const Recorded As String = "{""exitCode"":0,""data"":{""user"":{""TEMP"":{""present"":true,""expanded"":""C:\\U\\Temp""," &
        """folder"":{""exists"":true,""driveRoot"":""C:\\"",""driveKind"":""NVMe"",""freeBytes"":1073741824}},""TMP"":{""present"":false}}," &
        """machine"":{""TEMP"":{""present"":true,""expanded"":""C:\\WINDOWS\\TEMP""},""TMP"":{""present"":true,""expanded"":""C:\\WINDOWS\\TEMP""}}," &
        """candidates"":[{""root"":""R:\\"",""kind"":""RAM"",""freeBytes"":1,""totalBytes"":2},{""root"":""D:\\"",""kind"":""SSD"",""freeBytes"":5,""totalBytes"":9}]}}"

    Private Sub Check(name As String, ok As Boolean, Optional detail As String = Nothing)
        SelfTest.Check(name, ok, detail)
    End Sub

    Private Function Refused(reason As String, message As String) As String
        Dim answer As New JsonObject() From {{"reason", JsonValue.Create(reason)}, {"message", JsonValue.Create(message)}}
        Return TempDirModel.ProblemText(answer, 12, "en")
    End Function

    Friend Sub Run()
        Dim model = TempDirModel.Parse(JsonNode.Parse(Recorded))
        Check("tempdir:parse-current", model IsNot Nothing AndAlso model.UserTemp = "C:\U\Temp" AndAlso model.DriveKind = "NVMe" AndAlso
              model.DriveRoot = "C:\" AndAlso model.FreeBytes.GetValueOrDefault() = 1073741824L)
        Check("tempdir:parse-fallback-to-machine", model IsNot Nothing AndAlso model.UserTmp Is Nothing AndAlso
              model.EffectiveTmp = "C:\WINDOWS\TEMP" AndAlso model.EffectiveTemp = "C:\U\Temp")
        Check("tempdir:drives-without-ram", model IsNot Nothing AndAlso model.Drives.Count = 1 AndAlso model.Drives(0).Suggested = "D:\Temp")
        Check("tempdir:parse-no-data", TempDirModel.Parse(Nothing) Is Nothing AndAlso TempDirModel.Parse(JsonNode.Parse("{""exitCode"":1}")) Is Nothing)

        Dim cases As String()() = {
            New String() {"refusing protected target ""E:\\t"": it is on a removable drive", "tmp.ref.external"},
            New String() {"refusing protected target ""\\\\s\\t"": a network or device path cannot hold TEMP", "tmp.ref.network"},
            New String() {"refusing protected target ""D:\\"": a drive root cannot be TEMP", "tmp.ref.root"},
            New String() {"refusing protected target ""D:\\t"": its drive is not NTFS or ReFS", "tmp.ref.fileSystem"},
            New String() {"refusing protected target ""C:\\Windows\\t"": it is inside the Windows folder", "tmp.ref.system"},
            New String() {"""D:\\data folder"" is not empty; TEMP needs an empty or new folder", "tmp.ref.notEmpty"},
            New String() {"a TEMP folder path cannot contain % or ;: ""D:\\a;b""", "tmp.ref.chars"}}
        For Each row In cases
            Dim said = Refused("protected-target", row(0))
            Check("tempdir:refusal-" & row(1), said = TempDirTexts.T(row(1), "en"), said)
        Next
        Dim unknown = Refused("protected-target", "something new")
        Check("tempdir:refusal-unknown-kept", unknown.Contains("something new"), unknown)
        Check("tempdir:no-answer", TempDirModel.ProblemText(Nothing, -1, "en").Contains("exit -1"))
        Check("tempdir:texts-complete", TempDirTexts.Missing().Count = 0, String.Join(",", TempDirTexts.Missing()))
    End Sub

End Module
