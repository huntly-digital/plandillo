# plandillo-cli

`plandillo-cli` calls the tools of a Plandillo board from a shell. An agent without an MCP connection, a script or a CI job gets the same tools as over MCP: the same names, arguments, results and errors. It talks to the board's `/mcp` endpoint, so the access mode, tool switches, call log and agent attribution set in **Integrations** apply to it too.

## Install

**From your board (macOS, Linux, Windows).** **Integrations → Agent setup → Terminal: plandillo-cli** copies a command for your board:

```sh
curl -fsSL https://plans.example.com/api/cli/install.sh | PLANDILLO_URL=https://plans.example.com sh
```

```powershell
$env:PLANDILLO_URL='https://plans.example.com'; irm https://plans.example.com/api/cli/install.ps1 | iex
```

The script downloads the latest release from GitHub, checks it against `checksums.txt`, installs it into `~/.local/bin` (Windows: `%LOCALAPPDATA%\Programs\plandillo-cli`, added to `PATH`) and opens the browser sign-in. Run it again to update.

**Homebrew.**

```sh
brew install huntly-digital/tap/plandillo-cli
plandillo-cli login https://plans.example.com
```

`brew upgrade plandillo-cli` updates it. Scoop, winget and Linux packages are planned.

**From source.** In a Plandillo checkout, `make cli` builds `bin/plandillo-cli`.

`plandillo-cli version` prints the installed version.

## Sign in

```sh
plandillo-cli login https://plans.example.com
```

The browser opens: pick the workspace and approve. Clear the write checkbox for read-only access, and add `--code` to authorize Code Mode as well. Without a browser (SSH, CI), copy a workspace token from **Integrations** and pass it on stdin:

```sh
plandillo-cli login https://plans.example.com --with-token < token.txt
```

To approve in a browser on another device, such as your phone, see [Connecting remotely](agents.md#connecting-remotely).

In CI, set `PLANDILLO_URL` and `PLANDILLO_TOKEN` as secrets instead; the token overrides any saved sign-in. Check the result with `plandillo-cli status`.

The sign-in is saved in your config directory (`plandillo/cli.json`, readable only by you) and sent only to the board it belongs to. For a second board, point `PLANDILLO_CLI_CONFIG` at another file. `plandillo-cli logout` deletes it.

## Use

```sh
plandillo-cli get_today
plandillo-cli --agent claude get_task --id TRK-07
plandillo-cli create_tasks @tasks.json
plandillo-cli move_tasks --ids '["TRK-07"]' --status done
plandillo-cli code 'return await codemode.get_board({project: "TRK"})'
```

Any tool can be called by name, with arguments as one JSON object, `@file.json`, `-` for stdin, or `--ARG VALUE` per top-level field. `plandillo-cli tools` lists what this sign-in may call. The result is compact JSON on stdout, ready for `jq`; errors go to stderr as `code: message`. `--agent` (or `PLANDILLO_AGENT`) sets the name shown in task history, and `--pretty` indents the output.

Exit codes: `0` success, `1` the tool returned an error, `2` wrong command, option or JSON, `3` not signed in or not allowed (run `status`), `4` the board did not answer.

Every command, argument and error is in the [`plandillo-reference`](../skills/plandillo-reference/SKILL.md) skill. `plandillo-cli skills update` keeps the agent skills installed for Claude Code and Codex in step with the CLI, and `plandillo-cli hook` and `runner` are covered in [`plandillo-setup`](../skills/plandillo-setup/SKILL.md).

## Verify a download

Each release on [GitHub](https://github.com/huntly-digital/plandillo/releases) has a `checksums.txt` (the installer checks it for you) and a signed build provenance attestation for every archive, which proves the file was built by this repository's release workflow:

```sh
gh attestation verify plandillo-cli_darwin_arm64.tar.gz --repo huntly-digital/plandillo
```

The macOS binary is not notarized yet and the Windows binary has no Authenticode signature, so Gatekeeper or SmartScreen may warn when you open a file downloaded in a browser. Files fetched by the installer are not quarantined, and the Homebrew cask clears the quarantine on install.

## Remove

Delete the binary (`~/.local/bin/plandillo-cli`, or `brew uninstall plandillo-cli`) and run `plandillo-cli logout` first if you want the saved sign-in gone.
