<h1 align="center">
  <img src="internal/ui/desktop/assets/mark.svg" width="36" height="36" align="center" alt=""> Z AI Hub
</h1>

<p align="center">
  <strong>Manage OpenAI Codex and Google Antigravity profiles in one local dashboard.</strong><br>
  See which profile is active, which is next, and when your quota resets.
</p>

<p align="center"><sub>Preview data is synthetic.</sub></p>

<p align="center">
  <a href="#get-started">Get started</a> &nbsp;·&nbsp;
  <a href="https://github.com/zcop/zss-ai-hub/actions/workflows/build.yml?query=branch%3Amain+is%3Asuccess">Preview builds</a> &nbsp;·&nbsp;
  <a href="LICENSE">License</a>
</p>

### Desktop · Windows

Compare five-hour and weekly balances side by side. The native Windows app supports profile switching for Antigravity.

![Windows dashboard showing active and next profiles for Codex and Antigravity, with quota bars and reset times](.github/assets/desktop.png)

### Terminal · Linux and macOS

Press **R** to switch to the next eligible profile. The optional Codex relay can switch automatically when a profile runs out of quota.

![Z AI Hub terminal dashboard with the next Codex profile selected, relay status, and keyboard shortcuts](.github/assets/terminal.png)

### Get started

1. Install the provider CLI you use, `codex` or `agy`.
2. Sign in to GitHub and open the latest successful [build](https://github.com/zcop/zss-ai-hub/actions/workflows/build.yml?query=branch%3Amain+is%3Asuccess). Under **Artifacts**, download your platform’s archive and extract both programs together.
3. Open `zai-desktop.exe` on Windows or run `./zai` on Linux or macOS. Press **F2** for **Accounts** to sign in or import your current Codex login.

[Z-SS](https://z-ss.com) · [Noncommercial redistribution license](LICENSE)
