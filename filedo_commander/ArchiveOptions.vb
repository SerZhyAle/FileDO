Option Strict On
Option Explicit On
Option Infer On

' The owner's choices for archives (FILEDO-0457, Settings > Programs > Archives): the settings' names and
' how the window reads and writes them. No setting here, or anywhere, keeps an archive or container password.
Public Module ArchiveOptions
    Public Const OpenOnEnterSetting As String = "archives.openOnEnter"
    Public Const PackFormatSetting As String = "archives.packFormat"          ' "auto" | "zip"
    Public Const UnpackFolderSetting As String = "archives.unpackFolder"
    Public Const BackgroundSetting As String = "archives.background"
    Public Const DeleteCopiesSetting As String = "archives.deleteCopies"
    Public Const PackAuto As String = "auto"
    Public Const PackZip As String = "zip"
End Module

Partial Public NotInheritable Class CommanderWindow

    Friend ReadOnly Property ArchivesOpenOnEnter As Boolean
        Get
            Return _store.SharedPart.GetFlag(ArchiveOptions.OpenOnEnterSetting, True)
        End Get
    End Property

    ' "auto": 7z when 7-Zip is on this PC, else zip.
    Friend ReadOnly Property ArchivePackFormat As String
        Get
            Return If(_store.SharedPart.GetString(ArchiveOptions.PackFormatSetting, ArchiveOptions.PackAuto) = ArchiveOptions.PackZip,
                      ArchiveOptions.PackZip, ArchiveOptions.PackAuto)
        End Get
    End Property

    Friend ReadOnly Property ArchivesUnpackFolder As Boolean
        Get
            Return _store.SharedPart.GetFlag(ArchiveOptions.UnpackFolderSetting, True)
        End Get
    End Property

    Friend ReadOnly Property ArchivesInBackground As Boolean
        Get
            Return _store.SharedPart.GetFlag(ArchiveOptions.BackgroundSetting, True)
        End Get
    End Property

    Friend ReadOnly Property ArchivesDeleteCopies As Boolean
        Get
            Return _store.SharedPart.GetFlag(ArchiveOptions.DeleteCopiesSetting, True)
        End Get
    End Property

    Friend Sub SetArchiveDeleteCopies(deletes As Boolean)
        SetOperationFlag(ArchiveOptions.DeleteCopiesSetting, deletes)
        ArchiveViews.KeepUntilExit = Not deletes
    End Sub

    ' The kinds 7-Zip opens and FMS_Win takes, from the settings.
    Private Sub ApplyArchiveKinds()
        Places.SevenZipKinds = Places.KindsOf(_store.SharedPart.GetString(Places.SevenZipKindsSetting), Places.DefaultSevenZipKinds)
        Places.FmsKinds = Places.KindsOf(_store.SharedPart.GetString(Places.FmsKindsSetting), Places.DefaultFmsKinds)
    End Sub

    ' A typed list of kinds; an empty one, or the usual one, is not stored.
    Friend Sub SetArchiveKinds(setting As String, typed As String)
        Dim usual = If(setting = Places.SevenZipKindsSetting, Places.DefaultSevenZipKinds, Places.DefaultFmsKinds)
        Dim kinds = Places.KindsOf(typed, usual)
        _store.SharedPart.SetString(setting, If(kinds.SequenceEqual(usual), Nothing, String.Join(" ", kinds)))
        SaveShared()
        ApplyArchiveKinds()
        RefreshArchiveKinds()
    End Sub

End Class
