# Skald

Skald turns speech into text on your device. It detects English, German, and Slovene. The Linux window also reads text aloud.

## Linux

Use Go 1.27.4, a C compiler, pkg-config, and patchelf. The build needs development headers for EGL, Wayland, X11, Xcursor, Xfixes, XCB, xkbcommon, and Vulkan.

On Debian or Ubuntu, install the development packages with:

```sh
sudo apt install build-essential pkg-config patchelf libegl-dev libwayland-dev libx11-dev libx11-xcb-dev libxcursor-dev libxfixes-dev libxcb1-dev libxcb-xkb-dev libxkbcommon-dev libxkbcommon-x11-dev libvulkan-dev
```

Build and install Skald in `~/.local`:

```sh
make install
```

Add `~/.local/bin` to your `PATH` if needed. Run `make uninstall` to remove the files that `make install` adds.

Download the speech model once. To use speech playback in the window, also download the voice.

```sh
skald fetch stt
skald fetch tts
```

The downloads are about 800 MB and 129 MB. By default, Skald stores them in `$XDG_DATA_HOME/skald/models` or `~/.local/share/skald/models`. Run the ModelSieve command that Skald prints before the first load. ModelSieve does not inspect ONNX files.

Run `skald` to dictate in the terminal. Press Ctrl+C to stop and transcribe the final phrase. Use `skald -once -c` to copy and print one phrase. Clipboard copying requires `wl-copy` on Wayland or `xclip` on X11.

Use `skald -wav FILE` to transcribe a 16 kHz WAV file. Use `-models DIR` to read models from a different directory.

Run `skald gui` or open Skald from the application menu. Click Record to dictate into the text area. Select text to read it aloud, or leave the selection empty to read the entire text. Pick EN, DE, or SL for speech playback.

## Android

The keyboard targets arm64 phones with Android 10 or later. The APK and its tests build on the host. Phone acceptance and the runtime privacy gate remain open.

Build the debug APK with `cd android && ./gradlew assembleDebug`. On a test phone after privacy acceptance, open Skald Keyboard. Enable the keyboard, grant microphone access, and download the speech model. Use the globe key to switch to Skald in a text field. Tap the microphone to start or stop dictation.

## Privacy and tests

Skald downloads models when you request them. It verifies their size and SHA-256 hash before it publishes them. Speech recognition and playback use local models.

The Linux recognizer and speech tests used a network system call trace. They made no internet socket calls on the tested paths. The tests do not cover every runtime path. The Android library scan found diagnostic strings about telemetry and no identified collector URL. The phone trace remains open.

Run `make quality` for Go checks and tests. It requires both model groups. Run `make bench` to measure the five-second decode time. The best measured median was 306 ms against a 300 ms target. Live microphone, speaker, and phone checks remain open.

See [NOTICE](NOTICE) for model and library credits.
