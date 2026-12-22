# Linux game sessions

Run `modavd play 3 com.example.game/.Main --wait` with your instance number and package. Fishtank requires X11 or XWayland. A missing or unverified window prevents app launch. A cold boot may leave the emulator running.

A drawn guest window is not a loading-complete signal. The initial check lasts up to five seconds. With `--wait`, the game counts as exited only after 12 continuous seconds with the app out of the foreground and its main process absent. A login screen keeps the wait active while the game process is still running. Canceling observation leaves the guest running. Headless macOS Next has no game entry.
