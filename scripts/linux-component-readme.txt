ModAVD Manager · Linux x64 (experimental / 实验性)

Start the desktop manager with ./modavd-gui --root <existing-root>.
Run the CLI with ./modavd --root <existing-root> check; its version and protocol
are available without an SDK: ./modavd version --json.
./modavd-gui --browser opens the same manager page in your system browser.

The desktop artifact targets Ubuntu 24.04 x86-64. Both GUI modes need GTK 3
and WebKitGTK 4.1 (libgtk-3-0t64 and libwebkit2gtk-4.1-0). If those libraries
are missing, use the standalone CLI. The GUI is not a browser-only binary.
Its page displays only the confirmed package version of the selected root.
No full Linux package updater is supplied.

图形入口：./modavd-gui --root <已有根目录>；命令行：./modavd --root <已有根目录> check。
加 --browser 可改用系统浏览器；仍需 GTK 3、WebKitGTK 4.1。无这些库可直接使用 CLI。
主页仅显示所选根目录可确认的整包版本，管理器号可用 ./modavd version --json 查。

KVM, the official Linux SDK, Preview engine and Android 17 image come from
your environment, not this ZIP. The separate Fishtank binary opens an emulator
instance window; it is not the manager's GTK window. For the supported layout:
https://github.com/ModAVD/ModAVDManager/blob/main/README.en.md
中文配置说明：https://github.com/ModAVD/ModAVDManager/blob/main/README.md
