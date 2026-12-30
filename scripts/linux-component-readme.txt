ModAVD Manager · Linux x64 (experimental / 实验性)

This is the manager's back end: CLI, HTTP API and MCP server. Its page opens in
your system browser. Both programs run without GTK or any other library.

Open the manager with ./modavd-gui --root <existing-root>. Without a display, or
with --no-window, it only prints the address of the login file.
Run the CLI with ./modavd --root <existing-root> check; its version and protocol
are available without an SDK: ./modavd version --json.

For a desktop window use a community front end such as FlutterUI:
https://github.com/ModAVD/ModAVD-FlutterUI
ModAVD Linux full packages can include it; their own modavd-gui then opens it.

The page displays only the confirmed package version of the selected root.
This ZIP does not update itself. The manager inside a ModAVD Linux full package
updates that package.

这是管理器的后端：命令行、HTTP API 和 MCP 服务，管理页面在系统浏览器里打开。两个程序都不需要 GTK 等运行库。

打开管理器：./modavd-gui --root <已有根目录>；没有桌面环境或加 --no-window 时，只输出登录文件的地址。
命令行：./modavd --root <已有根目录> check。
桌面窗口由社区界面提供，例如 FlutterUI（地址见上）。ModAVD Linux 整包可以自带它，整包里的 modavd-gui 会打开它。
此 ZIP 不会自动更新；ModAVD Linux 整包里的管理器可以更新整包。
主页仅显示所选根目录可确认的整包版本，管理器号可用 ./modavd version --json 查。

KVM, the official Linux SDK, Preview engine and Android 17 image come from
your environment, not this ZIP. The separate Fishtank binary opens an emulator
instance window. For the supported layout:
https://github.com/ModAVD/ModAVDManager/blob/main/README.en.md
中文配置说明：https://github.com/ModAVD/ModAVDManager/blob/main/README.md
