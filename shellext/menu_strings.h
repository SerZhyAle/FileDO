#pragma once

// Frozen Win32 STRINGTABLE resource IDs for FileDOShell.dll (FILEDO-0868).
// Command::GetTitle and classic MUI indirect strings (@<dir>\FileDOShell.dll,-<id>)
// share these values; never renumber a shipped ID.
// "File DO.." stays untranslated as the product brand label.

// File "File DO.." context menu (101..110)
#define IDS_MENU_SECURE          101
#define IDS_MENU_SECURE_DEL      102
#define IDS_MENU_SECURE_WIPE     103
#define IDS_MENU_SECURE_RENAME   104
#define IDS_MENU_UNSECURE        105
#define IDS_MENU_UNSECURE_DEL    106
#define IDS_MENU_UNSECURE_START  107
#define IDS_MENU_WIPE            108
#define IDS_MENU_CHECK           109
#define IDS_MENU_INFO            110

// Folder "File DO.." context menu (201)
#define IDS_MENU_OPEN_ASSISTANT  201

// .fd-sec document type and open verb (301..302)
#define IDS_FDSEC_TYPE           301
#define IDS_FDSEC_OPEN_VERB      302

// .fdd disk container type and verbs (401..410)
#define IDS_FDD_TYPE             401
#define IDS_FDD_MOUNT            402
#define IDS_FDD_MOUNT_RO         403
#define IDS_FDD_UNMOUNT          404
#define IDS_FDD_INFO             405
#define IDS_FDD_VERIFY           406
#define IDS_FDD_COMPACT          407
#define IDS_FDD_PASSWORD         408
#define IDS_FDD_SEAL             409
#define IDS_FDD_EXPORT           410

// FileDO Commander folder menu (501)
#define IDS_COMMANDER_OPEN       501
