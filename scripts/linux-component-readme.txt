ModAVD Manager · Linux x64 (experimental / 实验性)

Start the desktop manager with ./modavd-gui --root <existing-root>.
Run the CLI with ./modavd --root <existing-root> check; its version and protocol
are available without an SDK: ./modavd version --json.
./modavd-gui --browser opens the same manager page in your system browser.

The desktop artifact targets Ubuntu 24.04 x86-64. modavd-gui needs GTK 3 and
WebKitGTK 4.1 (libgtk-3-0t64 and libwebkit2gtk-4.1-0), also with --browser.
Without those libraries use modavd-gui-browser, which needs none of them and
opens the page in your system browser, or the CLI.
Its page displays only the confirmed package version of the selected root.
This ZIP does not update itself. The manager inside a ModAVD Linux full package
updates that package.

图形入口：./modavd-gui --root <已有根目录>；命令行：./modavd --root <已有根目录> check。
加 --browser 可改用系统浏览器，仍需 GTK 3、WebKitGTK 4.1。没有这些库时，用 ./modavd-gui-browser（在系统浏览器里打开）或 CLI。
此 ZIP 不会自动更新；ModAVD Linux 整包里的管理器可以更新整包。
主页仅显示所选根目录可确认的整包版本，管理器号可用 ./modavd version --json 查。

KVM, the official Linux SDK, Preview engine and Android 17 image come from
your environment, not this ZIP. The separate Fishtank binary opens an emulator
instance window; it is not the manager's GTK window. For the supported layout:
https://github.com/ModAVD/ModAVDManager/blob/main/README.en.md
中文配置说明：https://github.com/ModAVD/ModAVDManager/blob/main/README.md
