# Linux game sessions

Run `modavd play 3 com.example.game/.Main --wait` with your instance number and package. Fishtank requires X11 or XWayland. A missing or unverified window prevents app launch. A cold boot may leave the emulator running.

A drawn guest window is not a loading-complete signal. The initial check lasts up to five seconds. Optional observation ends when the main process is absent and the app has been out of the foreground for 12 continuous seconds. Canceling observation leaves the guest running. Headless macOS Next has no game entry.
