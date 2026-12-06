#define AppName "MirrHub"
#define AppPublisher "ZYIYCN"
#ifndef ProductVersion
  #define ProductVersion "0.0.0"
#endif
#ifndef TargetArch
  #define TargetArch "amd64"
#endif
#ifndef InstallArchitecture
  #define InstallArchitecture "x64compatible"
#endif
#ifndef PayloadDir
  #define PayloadDir "..\dist"
#endif
#ifndef OutputDir
  #define OutputDir "..\dist"
#endif

[Setup]
AppId={{9F9636B8-1A54-4EA7-8F5D-4EAA3270A78A}
AppName={#AppName}
AppVersion={#ProductVersion}
AppPublisher={#AppPublisher}
DefaultDirName={autopf}\MirrHub
DefaultGroupName=MirrHub
UninstallDisplayIcon={app}\mirrhub.exe
SetupIconFile={#PayloadDir}\mirrhub.ico
LicenseFile={#PayloadDir}\LICENSE
ArchitecturesAllowed={#InstallArchitecture}
ArchitecturesInstallIn64BitMode={#InstallArchitecture}
PrivilegesRequired=admin
OutputDir={#OutputDir}
OutputBaseFilename=mirrhub-{#ProductVersion}-windows-{#TargetArch}-setup
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes
RestartApplications=no
Uninstallable=yes

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Additional shortcuts:"; Flags: unchecked

[Files]
Source: "{#PayloadDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\MirrHub"; Filename: "{app}\mirrhub.exe"
Name: "{group}\Uninstall MirrHub"; Filename: "{uninstallexe}"
Name: "{autodesktop}\MirrHub"; Filename: "{app}\mirrhub.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\mirrhub.exe"; Description: "Launch MirrHub"; Flags: postinstall nowait skipifsilent
