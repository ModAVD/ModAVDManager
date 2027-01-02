# Graphical manager

[简体中文](../zh/manager.md) | **English** · [Back to README](../../README.en.md) · [Documentation](README.md)

The graphical manager runs a local server bound to `127.0.0.1` with all HTML, CSS and JS embedded in the binary. Opening the interface requires no network connection. Phones in the same network can connect only after you turn on [phone access](#phone-access).

## Windows

Double-click `ModAVD.exe` in the package root. The window opens with the following fallback chain:

1. **Wails native window** (preferred; requires WebView2 runtime ≥ `131.0.2903.40`).
2. **Edge app window** (`msedge --app`, using an isolated profile per root folder).
3. **Default browser** (if neither option above is available).

> [!TIP]
> Set `MODAVD_UI_WINDOW=edge` before launching `ModAVD.exe` to skip Wails and open an Edge app window directly.

### Key features

Choose **Custom** under Resolution in the full creation form or an instance’s settings. See [display settings](instances.md) for size limits, rotation and DPI.

- **Instance cards and actions**: Live screen thumbnails when online, status, and the current step, percentage and time left of creations, boots and other tasks. Android 14 instances are marked “14” after the name. Create, start and shut down instances (**Start** shows the emulator window; no restart). Extra large cards, and large ones with room for it, have a row of apps at the bottom: a click opens one in that instance, starting it first when it is off. The apps you installed are shown until you choose others under **Add**.
- **Creating an instance**: Click **Create instance** and an empty card appears among the others: enter a name, choose memory and processor, and create it. **All options** opens the rest on the right side of the window: number, frame rate, resolution, orientation, storage size and data encryption. A storage limit can only be raised afterwards, and encryption cannot be changed. When creating several instances, the manager reserves their numbers first, then creates them one after another, with a number after the name. While components are missing or virtualization is off, the button says **Download** or **Get help** instead.
- **Instance storage location**: Open **All options** when creating an instance, or use the clone panel to enter the full path to another local folder. Leave blank for the default location. See [Instance storage location](instances.md#instance-storage-location).
- **Import and export**: For a Next instance in the Windows bundle, shut it down and choose **Export instance** under **More** in its settings. To restore a trusted backup, select **Import instance** at the top. The status line shows **Copying data** or **Rebuilding disk**, and the button changes to **Cancel import**. If you leave the name blank and the name is already in use, the manager adds a number. See [backup and restore requirements](cli.md#clone-and-delete).
- **Instance settings**: Click **⋯** on a card. The settings open on the right side of the window and the cards make room. Click **⋯** again, the close icon at the top right, or press `Esc` to close them; **⋯** of another instance switches to it. What an instance does not support is not shown.
  - At the top: **Apps**, **Import games** and **Open folder**. Click the name in the title to rename the instance.
  - **Apps**: install an APK (on Windows straight from the chosen file, without a copy), open installed and system apps, or open one by package name (or `package/Activity`); the pin chooses whether an app is shown on the card. If the instance is off, opening an app starts it first.
  - Windows only: **Send to desktop** beside an app on the **Apps** page creates a desktop shortcut named "app - instance" with the app's icon. Double-clicking it starts the instance and opens the app, or just opens the app when the instance is running. After moving the ModAVD folder, delete the old shortcut and send the app again. A shortcut knows only the instance number: if you delete the instance and create one with the same number, it opens the new one.
  - **App proxy**: select the apps that use a proxy; the system proxy can be used directly, and the connection tested. Android 17 instances take saved changes at the next start, Android 14 instances at once while running.
  - Changes to performance, display, sound and running apps take effect after **Save**; one that needs a restart is marked next to its name. Unsaved changes are kept when you switch to another instance or close the settings, and are lost when the manager window closes. Diagnostics mode and the card size change at once.
  - **Smart memory optimization**: Turn it on under **Running apps**; it is off by default. It clears Android's file cache once at boot. Later, while the instance is idle and its window is not in the foreground, it clears the cache and returns QEMU memory that is not in use to Windows. Memory use drops, but games may stutter. It applies as soon as it is saved and is available for Windows new-engine Google Play instances with KernelSU.
  - **ARM64 translator**: Choose **Auto**, **Google** or **Digitalis** under **System**. It takes effect at the next cold boot. On Windows and Linux, **Auto** prefers Digitalis and falls back to Google when Digitalis is unavailable. [Linux](linux.md#digitalis) loads KernelSU automatically for Digitalis, giving the guest ADB shell root access. See `next_translator` in [Advanced settings](advanced.md#switch-reference) for the rules.
  - **Graphics backend**: Linux only. Choose **Vulkan** (the default) or **OpenGL** under **System**. It takes effect at the next cold boot. If the picture of a game is corrupted or it crashes, try the other one. OpenGL loads KernelSU, giving the guest ADB shell root access. The setting is hidden while the KernelSU component is incomplete or turned off, or with software rendering.
  - **Package installer**: Choose InstallerX or Android's own under **System**. It takes effect at the next cold boot and is available for Google Play instances on the Windows new engine only. The line below says what saving will do, and why InstallerX is not in use when it is not. See [Package installer](instances.md#package-installer-next-engine) for the rules.
  - **More** and **System** have key mapping, app proxy, storage (limit, free up space), boss key, device profile, copying, root access for apps or KernelSU, Play Store, OpenGL ES version, execution bridge and instance info. **Device profile** can also set the CPU and GPU names that apps read (Windows and Linux Next with KernelSU). Fill in the names of the selected model and edit them, or leave them empty for the image's own. They apply after a cold boot and change neither performance nor Vulkan devices. A storage limit or device that is not saved yet is marked with a dot on its row and is saved together with the other changes. The storage limit of an Android 17 instance can only be changed while it is off; saving while it runs saves the other changes and keeps the limit until you save again after shutting it down.
  - **Key mapping** (Windows only) manages key mapping profiles: switch, turn off, create, rename, copy, replace, export and delete them, or import one from a file, LDPlayer or another instance (MuMu profiles can only be viewed). Changes are saved at once and can be undone. Key positions are set in the emulator window: **Set keys in the window** switches to it. Android 17 instances also have macros: set the trigger key and add or remove steps under **Macros**; step positions, preview and timeline are in the **Macro editor**. Changing macros needs the emulator window to be open. Open **Recordings** to edit or import recordings offline, then choose **Save recordings**. Copying to another instance writes to that instance immediately.
    - In a compatible Android 17 window, choose **Swipe to cursor** under **Add control**, set the start point on the picture and bind a key. Point at the target and press the key once to swipe there and lift automatically. Keep a compatible emulator window open to import, change or enable these profiles.
  - **Free up space**: Starts at once while the instance is off. While it runs you are asked first; it is shut down and started again the same way afterwards. The progress, canceling and the result are on the same page, also when you leave it and come back.
    Once Windows starts replacing the disk, it may be too late to cancel. ModAVD cannot undo a completed replacement. If ModAVD detects a change to the disk or its copy, it keeps the instance off and asks you to check both files even if you clicked **Cancel**. You cannot copy or export the instance until you check the files. Follow [Disk management](cli.md#disk-management) to preserve both files.
  - **Copy instance**: The instance has to be off; the page has a button to shut it down. Enter a name for the new instance and click **Copy**. It cannot be copied when the drive has too little space or there are 9 instances already. Android 14 instances do not have this entry.
  - **System pages**: Root access for apps, KernelSU, Play Store, OpenGL ES version and the execution bridge each have a page. What needs a restart asks first; its progress, or the reason it failed, is on the same page, and leaving the page does not stop it.
  - **Start hidden**, **Run hidden** and **Open window**: one button at the top. While the instance is off it is **Start hidden**, which starts it without the emulator window, like `start --headless` on the CLI. Once the instance has started, the button switches between **Run hidden** and **Open window** without a restart. **Run hidden** closes the emulator window and the instance keeps running; the close button of the emulator window itself shuts the instance down. Switching while it runs is for Android 17 instances only; on Linux and macOS it also needs the standalone window program installed or bound, and on Linux X11 or XWayland. Where it is not possible the button is not shown.
  - At the bottom: **Force stop**, available after the instance has started (not on macOS), and **Delete**, which needs the instance to be shut down and deletes it once confirmed.
- **Layout**: **Layout** in the title row switches between automatic, custom and list, or gives all cards one size. Cards are small, medium, large or extra large: drag the lower right corner to resize one, drag its name to move it; with the focus on a card, `+` and `-` resize it too. Saved per Windows user and root folder in `%LOCALAPPDATA%\ModAVD\page-state.json`.
- **Selecting several**: click **Select**, then the cards, and start, start hidden, shut down or delete them together from the bar at the bottom. Instances that are not shut down or are busy with another task are skipped and never deleted. **Batch settings** changes performance, display, sound and running apps for all selected instances at once and saves only what you changed; with both Android versions selected, only the values both support are offered. Running instances use the changes after their next start, or click **Restart now** after saving; smart memory optimization applies as soon as it is saved. Keep the manager window open until they have restarted: the window shuts them down and starts them again, so if it is closed in between an instance may stay off and has to be started by hand. If the result of shutting down is no longer available after reconnecting, the manager asks you to check the instance rather than starting it again. An instance that is off has to be started by hand.
- **Status line**: what is going on, right after the title **Instances**. In this order: a task that failed or an instance that cannot start, something to look after (such as a drive that is nearly full), a shutdown that can still be canceled, what has just finished, and what is in progress; with nothing going on, how many instances run and the memory in use. Hover or click to open it: the reason, the steps, everything else, and the buttons for each. A failure stays until a retry succeeds, its details were viewed or **Got it** is clicked; installing another package or viewing another failure does not remove it.
- **Canceling a shutdown**: **Shut down** can be canceled for 3 seconds. The manager's service keeps the time, so closing the window meanwhile does not stop the shutdown; **Force stop** and the CLI do not wait.
- **Headless indicator**: Instances started hidden, or headless via the CLI, have a background icon after the name (“Running in the background without a window” on hover) and can be shut down from the manager. Hiding a windowed instance does not make it headless.
- **View screen**: Click a card's picture or **View screen** to make that instance large in place; the others become small pictures beside it, and a click on one switches to it. **Close** or `Esc` brings the layout back. Click, hold or drag on the large picture to tap, long-press or swipe in Android. New-engine instances on Windows follow the finger or mouse as it moves, with up to five fingers at once on a touch screen; on other instances a gesture is sent once on release. Taps, long presses, swipes and navigation keys are sent in order; inputs waiting to be sent are discarded if the preview is hidden, switched or its screen layout changes. If the manager is still checking the screen orientation, wait for the picture to settle and click again. The earlier click will not be sent. Click a text field in the picture and type: letters, Backspace, Enter and the arrow keys take effect at once, and words composed in an input method go to Android when you choose them. On a computer with a touch screen, **Screen keyboard** below the picture brings up the on-screen keyboard. Typing works for new-engine instances, also while their window is open. Below the picture are Back, Home, Recents, Screenshot and Open window. On Windows, the enlarged foreground preview has a frame rate cap of 15, 30 or 60 fps (15 by default); the choice is remembered for this installation. When the manager is unfocused it still uses 5 fps. Actual FPS depends on the resolution, on-screen content and computer performance, and does not change the emulator's own frame rate. Screenshots are saved at full size to the current user's Pictures folder. **Open window** brings the emulator window to the front; an Android 17 instance running in the background gets its window first, without a restart (not available for Android 14 instances, where the icon is hidden). On Linux it only opens the window and cannot raise one that is already open.
- **Components**: **Components** in the top bar opens on the right side of the window, and another click closes it (the same goes for **Problem reports** and **Settings**). The first line says whether instances can start: missing required components can be downloaded there, and when hardware virtualization is off the steps to turn it on are listed (Linux and macOS show the advice of the check instead, and on Linux the components are prepared by hand). Below are the results of the checks, the required and optional components, and leftover files of the early preview that can be removed. The entry flashes red when instances cannot start. Before a download, choose the source and read the full license agreement served by it; nothing is downloaded until you click **Agree and download**. The progress is shown on the same page, and an interrupted download can be continued.
- **Problem reports**: **Export logs** saves the logs to the desktop; they are not uploaded. Choose which instances to include and whether to add the full system report (Windows only). On Linux without a desktop folder they go to the home folder. **History** lists what is running, done and failed. A failure says why and what to do next, with buttons to start again, resume or delete the instance; unfold a line for details. Opening the page clears the failures it lists from the status line; later ones still show there, and **View details** opens the page at the failure.
- **Utilities and appearance**: Install APKs, open instance or root folders, and switch between light, dark and system themes. **Settings** in the top bar checks for and installs updates, lets you choose the update source (only the last four characters of a saved MirrorChyan CDK or GitHub token are shown) and the [update channel](maintenance.md#sources-and-credentials) (releases or previews), and configure an [update proxy](maintenance.md#update-proxy) and a [GitHub download mirror](maintenance.md#github-download-mirror); changes the interface color (presets, more colors, a color code, or a color picked from the screen, saved per Windows user; emulator title bars follow light and dark only, not this color); switches the language (Chinese or English); opens the installation folder; turns usage statistics on or off; and shows how much disk space instances, components, caches and logs take. On Linux only a [full package](maintenance.md#linux-full-package) can be updated here, without an update source or credentials; for other root folders Settings says that you have to update them yourself.

**Settings → General → Send usage statistics** is on by default. Start reports include the environment and a locally generated random ID. Each system account has separate IDs for production, development and regression tests. The IDs persist across upgrades. Turning reporting off stops reports from the manager, CLI and AUTO-MAS and clears the local reporting IDs. If you turn it back on, the next report gets a new ID. See [Privacy](https://modavd.github.io/en/guide/privacy#usage-count).

### Frame generation and super resolution (test)

New engine on Windows only, off by default. Turn them on under **Window picture** in the instance settings or with [`modavd set`](cli.md); they take effect when the window is reopened. The group is not shown when the window program does not support it.

- **Only the picture in the window changes**: the frame rate in Android is not raised, screenshots stay the same, and automation scripts gain nothing.
- **Frame generation**: choose AMD FSR, Intel XeSS or NVIDIA DLSS. Download its component first under **Components → Optional components**: the download starts after you have read and agreed to the vendor's license terms, and the files come from the vendor's official release. Uninstall it in the same place when it is no longer needed, after closing the emulator windows that use it. Without the component, or when the graphics card does not support it, the window opens as usual without added frames.
- **Frame multiplier**: 2× by default. Shown only when the graphics card supports more.
- **Super resolution**: enlarges the picture to 1080p, 1440p or 2160p. On its own it needs no component. Together with DLSS frame generation the picture is enlarged by DLSS, otherwise by FSR 1.
- **DLSS**: frame generation needs an NVIDIA RTX 40 series card or newer, uses about 1.4 GB more memory, and pauses while the window is not in the foreground. When the instance is started with its window, it also uses the game's depth information for a better picture.
- Both pause while the picture is in portrait and resume in landscape.

### Boss keys and the system tray

#### Boss keys (Windows only)

Each instance can have a global shortcut to hide its emulator window and press again to restore it.

- **Configuration**: In an instance's settings, click **Boss key**, click the shortcut on the page and press the new combination. It must include at least one of `Ctrl`, `Alt` or `Shift`; `Win` combinations are rejected. Click **Clear** to disable it, which can be undone. Changes are saved and apply immediately without restarting the instance.
- **Defaults and storage**: When unset, indices 0–9 default to `Ctrl+Alt+Shift+<digit>` (main digit row); indices above 9 have none. Stored as `instances.<i>.bossKey` in `mas-avd.json` (empty string means disabled), and editable via [`set <i> --boss-key`](cli.md#set).
- **Shared keys**: Assigning the same shortcut to multiple instances is allowed. Pressing it hides all bound windows if any is currently visible, and shows them all if all are hidden. It checks current visibility, so windows hidden by AUTO-MAS or `modavd window hide` are restored as well.
- **Scope and behavior**: Applies only to windowed instances. Hidden windows keep rendering, keep the screenshot channel working and leave no taskbar button; they reappear at the same position and size.
- **Registration and conflicts**: Registered by the manager (remains active while the manager is in the tray), only while a windowed instance using that key is running. If another program holds the key, the **Boss key** page asks for another one; it is saved all the same and works once that program exits.

#### System tray (Windows only)

Closing the manager window leaves it in the tray (if the tray icon cannot be created, the manager exits after running jobs finish):

- **Single left click**: After the double-click interval, show the manager or open a new manager window. Use the corresponding boss key to restore hidden instance windows.
- **Double click**: Hides or shows this root's manager windows while preserving page state, or opens one if none exists. When running in the default browser, double-clicking only opens the manager.
- **Right click**: The menu lists **Open manager**, running instances and **Exit**, in that order. Instances are sorted by number and show their number, title and window state. Click one to open or restore and bring its window forward. A running headless new-engine instance gets a window; a headless Classic instance has no window to open.
- **Right click → Open manager**: Restores existing manager windows first.
- **Right click → Exit**. While a full package update checks the version or downloads files, you can cancel the update and exit or keep the manager running to continue the update. If the download ends while the dialog is open, the manager tells you the current status. If the download has not stopped after 10 seconds, the manager stays open and prompts you to check History and try again later. It still waits for other jobs to finish. On exit, it closes this root's manager windows and restores hidden instance windows.

### Phone access

Windows only, off by default, and for use within the same LAN only. Once it is on, a phone in the same LAN can view and control the instances, type, start them and shut them down in its browser, with no app to install. It cannot create, delete or update instances, or change settings.

- **Connecting a phone**: open **Phone access** in the title bar, turn it on and scan the QR code, or enter the address in the phone's browser and then the 6-digit pairing code. When the computer is on several networks, choose the one the phone is on above the QR code. The QR code and the pairing code change every 2 minutes and work once; after 5 wrong tries they stop working until you click **New code**. No phone can be paired after the page is closed.
- **A phone that asks**: when a phone opens the address, the status line on the computer shows **A phone wants to connect** and the pairing code; the **Phone access** page need not be open. Click **Decline** if the phone is not yours: no new request appears for 5 minutes.
- **Paired phones**: up to 20, each **View** or **Control**. Changing that or removing a phone takes effect at once; a removal can be undone on the status line. A phone not used for 30 days has to be paired again.
- **A phone in use**: while a phone watches an instance, the status line shows **In use by a phone** and the name of the instance. Unfold it to disconnect the phone, which stays paired.
- **Networks**: the LAN addresses of physical network cards (also one given to an external Hyper-V virtual switch). No other virtual adapter is used. The phone and the computer have to be on the same network; connections from elsewhere are not accepted.
- **Public networks**: while Windows has the current network as **Public**, no connection is accepted, so that nothing stays open when you take the computer to a public place. If it is your home network, change it to **Private** in the network settings of Windows, or click **Allow this network** in **Phone access** and confirm. That holds for this one network; in another one you have to choose again. **Stop allowing** takes it back. A network without a router cannot be allowed by itself.
- **No usable network**: without the Windows service “Network List Service” the kind of a network is not known and the LAN cannot be used. With a network bridge, a team of network cards, or a Hyper-V virtual switch whose MAC address differs from the network card's, it is not certain which network the virtual adapter is in, and it cannot be used either. Connect the network card directly.
- **Port**: `20080` by default. When another program has it, the page offers a free one: click **Use this port**.
- **The phone cannot open the page**: check that the phone and the computer are on the same network and turn off mobile data on the phone. Then unfold **The phone cannot open the page**, click **Open** to get to the list of apps allowed through Windows Firewall, and tick **ModAVD manager**.
- **First page**: One card per instance; running ones show their picture. Hold a card, or tap **Layout**, to move and resize the cards. This is kept in the browser of that phone only and does not change the layout on the computer.
- To **control an instance**, tap, hold or swipe on the picture. New-engine instances follow your fingers as they move, up to five at once. On other instances the gesture is sent once, when you lift your finger, and multi-finger gestures and dragging while holding are not supported. If the instance rotates or reconnects, gestures on the old picture are canceled. Wait for the new picture and try again. If the phone says the screen orientation is being checked, wait for the check to finish before retrying. If you had the page open when you updated the manager, reload it. The buttons are in the black bars beside the picture when the phone lies on its side, and below the picture when it is upright. Picture quality can be Auto, Smooth, Standard or Sharp. There is no sound.
- **Full screen**: An Android browser goes full screen by itself while the phone is held sideways, and leaves it when the phone is upright again; or tap **Full screen**. After you leave it sideways, it does not come back by itself until the phone has been upright. Browsers on the iPhone have no full screen for web pages: add the page to the Home Screen and open it from there.
- **Starting and shutting down**: a start from a phone shows no emulator window. A shutdown waits 3 seconds and can be canceled meanwhile; phones cannot force one.
- **Typing**: tap a text field in the picture, then **Keyboard**. What you type, Backspace and Enter go to Android at once; words composed in an input method go when you choose them. Any language works, for new-engine instances, also while their window is open on the computer. When it cannot be used, **Keyboard** on the phone is grey and tapping it says why.
- **At the same time**: two phones can watch a screen at once, and each instance is given to one phone at a time.
- **In the background**: while phone access is on, closing the manager's window does not end the program.

> [!WARNING]
> The phone and the computer talk over unencrypted HTTP. Do not turn this on in a public Wi-Fi: others in the network may see the screen, what you type and the pairing credentials. A phone that can control an instance can use every account signed in there.

The settings and the paired phones are kept per Windows user and root folder in `%LOCALAPPDATA%\ModAVD\phone-<hash of the root folder>.json`, with only a hash of each phone's key and of each public network you allowed. The names and addresses of phones are written only to the log on this computer and are left out of exported logs; pairing codes, pictures and typed text are never logged.

## macOS

The macOS version is in development. See the [macOS guide](macos.md) for preparing a root folder, opening the manager and binding the standalone window.

## Linux

Linux and macOS ship only the back end (CLI, HTTP API, MCP) and the manager page, which opens in the browser. Desktop front ends come from the community: [FlutterUI](https://github.com/ModAVD/ModAVD-FlutterUI) for Linux and [ModAVD-Mac-UI](https://github.com/ModAVD/ModAVD-Mac-UI) for macOS.

When a Linux x64 full package includes FlutterUI, running the package's `modavd-gui` opens it. Without FlutterUI, when it cannot start, or with a manager that you downloaded separately, the manager page opens in the default browser. While FlutterUI is open, running the command again does not open a second one. See the [Linux x64 guide](linux.md) for build commands, launch options and headless usage.

## Local server and launch options

### Security and isolation

- Each launch generates a random token exchanged for a port-scoped HttpOnly cookie so managers for multiple roots never overwrite each other's session.
- Validates `Host` (preventing DNS rebinding) and `Origin`, with a strict CSP.
- One server runs per root folder; relaunching focuses or reopens the window. On Windows, state lives in `%LOCALAPPDATA%\ModAVD\` and logs are written to `<root>\logs\modavd-ui.log`; what the Go runtime reports when the manager crashes goes to `modavd-crash.log` beside it.
- Google Play instances on the Windows new engine trust this PC's adb by themselves, without the "Allow USB debugging" dialog. At every start the manager puts the adb public key of the current Windows user (`%USERPROFILE%\.android\adbkey.pub`, without the user and computer name after it) into the boot ramdisk, and it is added to the authorized keys before Android starts. Only this key is added, the ones already there stay, and the private key is never read. See [adb authorization](maintenance.md#adb-authorization) for the conditions and how to turn it off.

### Command-line options

Use `ModAVD.exe` on Windows, `ModAVD` on macOS, or `modavd-gui` on Linux.

| Flag | Platform | Description |
| --- | --- | --- |
| `--root <dir>` | All | Set the ModAVD root folder. |
| `--port <port>` | All | Set the local listening port (`0` for random). |
| `--no-window` | All | Start only the local server without opening a window or browser. |
| `--no-tray` | Windows | Show no tray icon and register no boss keys. The manager exits 60 seconds after the last page was closed, once running jobs are done. For third-party front ends with their own tray icon. |
| `--dev` | All | Expose the mock backend under `/dev/` for UI styling. |
| `--start <index>` | All | Start instance `index` with a window once ready (useful for desktop shortcuts). |
| `--launch <pkg[/Activity]>` | All | Used with `--start` to open an app once the instance is ready. |
| `--chrome-window` | macOS (arm64) | Open a separate Chrome app window, falling back to the default browser. |
| `--browser` | Linux x64 | Open in the default browser instead of FlutterUI, also when the manager reopens after an update. |

**`--start` behavior**:

- If a manager for the same root is already running, no second server is started; the request is forwarded to the running instance.
- Invalid instance indices or package names exit with code `2` without booting.
- Refusals from the manager (such as a busy instance) exit with code `1`.
- If the instance starts but the app is not installed or fails to launch, the failure appears only in the start job result (`app` field) and is not reflected in the exit code.
- The HTTP endpoint `POST /api/instances/{i}/start` also accepts an optional `launch` field.

**Windows output and exit codes**:

`--help` exits `0`; invalid arguments exit `2`. Redirected stdout/stderr receive usage and error text directly; interactive terminal launches write to the terminal; double-clicks and shortcuts show a dialog. Because PowerShell does not wait for GUI binaries, redirect output with `Start-Process`:

```powershell
(Start-Process .\ModAVD.exe '--help' -Wait -PassThru -RedirectStandardOutput help.txt).ExitCode
```

**Running commands directly on Windows**:

Given a command of the [command line](cli.md), `ModAVD.exe` runs only that command and does not open the manager. Commands, options, output and exit codes are those of `tools\modavd.exe`:

```powershell
.\ModAVD.exe --json status 3 | ConvertFrom-Json
```

- `update install`, `update recover` and `mcp` run only in `tools\modavd.exe`. Here they return `unsupported` (exit code `4`).
- A program that calls it should redirect stdout, or wait for the process to end and read its exit code. With neither a terminal nor a redirection, no output and no dialog is shown.
- PowerShell waits for it and sets `$LASTEXITCODE` only when its output goes into a pipeline. A plain assignment such as `$r = .\ModAVD.exe list` gets no output; write `$r = .\ModAVD.exe list | Out-String`.
- Use `tools\modavd.exe` when you type commands in a terminal. A terminal shows its prompt again without waiting for `ModAVD.exe`, and a command that asks for `y` competes with it for the keyboard.
- Keep using `--start` and `--launch` for desktop shortcuts. They open the manager and report errors.

For the HTTP API specification see [internal/ui/API.en.md](../../internal/ui/API.en.md) (to build your own front end, start at [Connecting a third-party front end](../../internal/ui/API.en.md#connecting-a-third-party-front-end)). Web assets live in `internal/ui/web/`. For restrictions on icon use, see [Manager icons](../architecture/ui-assets.md) and [NOTICE](../../NOTICE).

## Importing games

Copies games from MuMu, LDPlayer, a local Android 14 instance or another Android device into a ModAVD instance. Windows only. Start the target instance, then click **⋯** on its card and **Import games**.

1. **Choose the source.**
   - Local MuMu and LDPlayer instances are listed automatically. When the target runs Android 17, local Android 14 instances are listed too. For a stopped MuMu or LDPlayer instance, the manager first opens its disks read-only and reads app names from the installed APKs. If a name is unavailable, the list shows the package name for that app without starting the source. If the format is unsupported, the filesystem needs recovery or the app list cannot be read, the manager starts the source and connects over ADB. Running sources use ADB. Selecting a stopped Android 14 instance still starts it.
   - If MuMu or LDPlayer is not listed, click **Choose folder** and select its installation folder. The manager runs `MuMuManager.exe` or `ldconsole.exe` from it to list the instances, so choose only a folder you trust. If LDPlayer keeps `vms` outside its installation folder, select the data folder as well when asked.
   - For any other running Android device, use **Connect via ADB**: enable ADB debugging on the source and enter its local device debugging port, for example `58526` when the source shows `127.0.0.1:58526`. If the source asks to allow USB debugging, accept it there. `5037` and the ports reserved by ModAVD cannot be used. Only apps of the primary Android user can be imported. Reconnect after the source restarts or its port changes.
2. **Tick the games and data.** After ticking a game, expand **Data to import** to choose folders of `Android/data`. `files` is ticked by default; it usually holds the game resources and some saves. From an Android 14 instance the whole folder is transferred.
3. **Import.** Exit the game on the source and the target, then click **Import**. You can leave the page meanwhile; progress is also shown at the top of the window. Sign in again on the new instance afterwards. After a cancellation or failure, retry with the same selection; when some games failed, **Retry** imports only those.

Good to know:

- If the manager starts MuMu or LDPlayer to read a folder, it keeps the source running while you browse. Closing the page, switching sources, finishing an import or leaving the page idle for 10 minutes ends only that page’s session. The manager waits for the last session and all active requests to finish before trying to shut down a source it started. It leaves previously running instances and unverified processes alone. Listing sources and estimating sizes never start an instance. If listing games failed, refreshing retries the request and may start the source.
- Keep the target running. The manager uses ADB to transfer files and install apps on the target. If preflight cannot read the resources or identify the mounted OBB folder, the manager checks the source again over ADB. Transfers already in progress are never retried automatically.
- If another process in the same Windows session is using the source, or a disk read is still in progress when the emulator needs to start, wait for it to finish before retrying.
- Only the installation packages, the `.obb` files under `Android/obb/<package>/` and the public files you ticked are copied, as they are. If unreadable files were skipped, you are told at the end.
- Logins, and saves and settings in the app's private storage, are not transferred.
- By default the import stops at a different installation package or at a file with the same name but different content. With **Overwrite installed games** on (CLI `--overwrite`), Android checks the signature and version and updates the package. Files with the same name in the selected range are replaced, and files that exist only on the target are kept.
- Back up the saves on the target before overwriting. Replaced files cannot be recovered.

If the computer loses power during an import, `.modavd-import.*` temporary folders may be left on the target.

CLI example (copying official Arknights resources from LDPlayer instance 1 to running ModAVD instance 2):

```powershell
.\tools\modavd.exe game-sources
.\tools\modavd.exe import-game ldplayer 1 2 com.hypergryph.arknights --data files/Bundles
```

Use `index@installation` from `game-sources` to target a specific installation when multiple versions exist (with only a number, LDPlayer defaults to version 14). Keymap `--source-install` uses the same installation ID.

## Diagnostic mode

To troubleshoot a wait for adb during a Windows Next boot, look for `phase=adb-transport observed` in `logs\mas_<index>-boot-timing.log`. This works even with diagnostic mode off. Each cold boot records at most one such line. `last=offline` means the device was last seen offline, `last=missing` means it could not be found, and `missing_after_offline=true` means it went missing after being seen offline. An unobserved state appears as `unknown`. If the Windows Next engine reports boot completion before the first adb answer, the manager allows two more boot polls for the transport to settle. It attempts registration only if the private service confirms the device is missing. If this check sends no request, the existing transport notification can still trigger its normal retry. Both triggers share one send attempt without restarting the service. The manager still waits for Android itself to report a completed boot.

`track_interrupted=true` means device tracking failed to start or ended unexpectedly. In this case, `track_last` shows the state in the last valid device list. It cannot tell you whether the device stayed offline afterward. The flag stays `false` when the device comes online normally or the wait is canceled.

Diagnostic mode is available on supported platforms (Windows Classic and Next engines; not yet available on macOS). Toggle it in instance settings or via CLI:

```powershell
.\tools\modavd.exe set 0 --diagnostics on
```

> [!WARNING]
> Diagnostic logs, crash dumps and failed-boot screenshots may contain account or device details. Everything stays local and is never uploaded automatically; inspect files before sharing.

### While enabled

- **Retention**: Emulator output, logcat and archived crash dumps are kept for 30 days, along with the latest 20 failed-boot snapshots, under a separate 4 GiB per-instance history limit (independent of the ordinary shared 512 MiB pool). Bridge logs are retained during diagnostics. Active files are excluded from deletion and limits; logcat still rotates at a newline after 256 MiB.
- **Disk safety**: When free space drops below 20 GiB, cleanup falls back to ordinary rules and warns once, resuming when space recovers. Unreadable configuration skips deletion with a warning.
- **Guest buffers and capture**: `main`, `system` and `kernel` buffers grow to 32 MiB each; others stay at 16 MiB (at most 48 MiB extra guest memory). Host capture adds `kernel` and `dmesg`. Running instances switch immediately; stopped instances apply it at next boot.
- **External capture coexistence**: If AUTO-MAS or another tool already captures logcat for the same port and serial, the manager neither starts a duplicate capture nor kills the external process.
- **Crash dump archiving**: Before each start, a background task copies new ModAVD crash dumps into `logs\mas_<i>-crashdumps\` without blocking startup. Because the shared crashpad database cannot attribute dumps precisely to one instance, archives may include dumps from other instances.
- **Problem report scope**: `collect-info` collects up to 30 emulator logs and logcats per diagnostic instance (sharing a separate 1 GiB budget with archived dumps) plus up to 300 MiB of failed-boot snapshots. Running diagnostic instances also include all logcat buffers, `dmesg`, `meminfo` and `activity processes`. See [Checks and diagnostics](cli.md#checks-and-diagnostics).

When the bundled Digitalis manifest includes a version and patch count, the emulator version section of `summary.txt` lists both. Check the individual Windows Next Play instance's entry for the translator it used on its last cold boot.

### Disabling diagnostic mode

Running `modavd set <i> --diagnostics off` or turning it off in settings:

- Immediately trims closed emulator logs, logcats and bridge logs to the latest 10 each, keeps 3 failed-boot snapshots and deletes the instance's dump archive.
- Returns remaining files to the root's shared 512 MiB pool (which may evict older logs from other ordinary instances if over budget).
- Restores guest buffers and host capture to ordinary settings. The CLI reports deleted item counts and bytes; rerun if interrupted. The manager previews cleanup counts and asks for confirmation first. On Windows, both Classic and Next keep collecting regular logs.

The switch and first-enabled timestamp are stored in `mas-avd.json` under `instances.<i>.diagnostics` and `diagnosticsSince` (reenabling keeps the original timestamp).
