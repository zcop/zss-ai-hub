<h1 align="center">
  <img src="internal/ui/desktop/assets/mark.svg" width="36" height="36" align="middle" alt=""> Z AI Hub
</h1>

<p align="center">
  <strong>Local account and quota management for OpenAI Codex and Google Antigravity.</strong><br>
  Manage profiles, switching, usage checks, and optional local services while keeping each provider's chat client.
</p>

<p align="center"><sub>Development preview. Screenshots use synthetic data.</sub></p>

<p align="center">
  <a href="#install">Install</a> &nbsp;·&nbsp;
  <a href="#usage">Usage</a> &nbsp;·&nbsp;
  <a href="https://github.com/zcop/zss-ai-hub/actions/workflows/build.yml?query=branch%3Amain+is%3Asuccess">Builds</a> &nbsp;·&nbsp;
  <a href="LICENSE">License</a>
</p>

![Z AI Hub desktop dashboard showing provider profiles, quota bars, and reset times](.github/assets/desktop.png)

![Z AI Hub terminal dashboard showing the selected next profile and service status](.github/assets/terminal.png)

## Install

Install the provider CLI you plan to use, `codex` and/or `agy`, and make sure it is on `PATH`. Download the latest platform archive from the successful [GitHub Actions build](https://github.com/zcop/zss-ai-hub/actions/workflows/build.yml?query=branch%3Amain+is%3Asuccess).

### Linux

- CLI and TUI. Extract `zai`, then run `./zai` or install it in `~/.local/bin`.
- Desktop. Keep `zai` and `zai-desktop` together, then run `./zai-desktop`.

### macOS

Extract the archive, make the binaries executable with `chmod +x zai zai-desktop`, then run `./zai` for the CLI/TUI or `./zai-desktop` for the desktop preview.

### Windows

Keep `zai.exe` and `zai-desktop.exe` in the same folder. Run `zai.exe` from PowerShell or CMD, or open `zai-desktop.exe`.

## Usage

Initialize the local catalog, sign in, and inspect the first profile.

```bash
zai init
zai login codex work
zai accounts codex --check
zai usage codex work
```

On Windows, ZAI can optionally wrap the native `agy` command so ordinary `agy` invocations route through ZAI's local Antigravity gateway and profile management:

```bash
zai status agy-shell
zai enable agy-shell
zai disable agy-shell
```

Use `enable` when you want `agy` to use ZAI-managed profiles and switching; use `disable` when you want `agy` to call the native Antigravity CLI directly. Open a new PowerShell or CMD window after changing this setting.

Run `zai --help` for the command list. Detailed login, switching, relay, proxy, diagnostics, and platform instructions belong in the [Z AI Hub Wiki](https://github.com/zcop/zss-ai-hub/wiki).

Linux and macOS support shared Codex switching, scheduled monitoring, and the optional HTTPS relay. Windows supports the TUI, desktop profile management, and Antigravity switching. Native Windows Codex switching and the Codex relay are unavailable. The macOS desktop preview is unverified.

[Z-SS](https://z-ss.com) · [Noncommercial redistribution license](LICENSE)
