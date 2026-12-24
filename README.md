<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/plandillo-inverse.svg">
    <img src="web/public/plandillo.svg" alt="Plandillo" width="290">
  </picture>
</p>

<h3 align="center">A task board for you and your AI agent.</h3>

<p align="center">
  Plan in the browser. Claude Code, Codex or any MCP client picks up a task, ticks its checklist<br>
  and leaves a note with what it verified, and you watch it happen live on the same board.
</p>

<p align="center">
  <a href="https://github.com/huntly-digital/plandillo/actions/workflows/ci.yml"><img src="https://github.com/huntly-digital/plandillo/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/huntly-digital/plandillo/releases"><img src="https://img.shields.io/github/v/release/huntly-digital/plandillo" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/huntly-digital/plandillo" alt="License: MIT"></a>
</p>

<p align="center">
  <a href="https://plandillo.dev">Website</a> ·
  <a href="#install">Install</a> ·
  <a href="docs/agents.md">Agent setup</a> ·
  <a href="docs/hosting.md">Self-hosting</a>
</p>

<p align="center">
  <img src="docs/images/board-light.png" alt="A Plandillo project board with tasks grouped by status" width="820">
</p>

## Why Plandillo

- **One board for both of you.** You plan in the browser; your agent reads and updates the same tasks through MCP, Code Mode or the CLI. Its changes appear on your screen as it makes them.
- **Done means checked.** Each task carries the checklist you will check the work against. The agent ticks what it verified and records how before it marks the task done.
- **A wiki the agent keeps.** Every project has a wiki next to its board, so the next task starts with what the agent already learned instead of from scratch.
- **Your data, your machine.** One Docker container, SQLite in a folder you choose, no account. Self-host it for a team with private workspaces and PostgreSQL.
- **Light to run.** Written in Go with the React UI embedded in one binary. Fits on a small VPS or a home server.

## How it works

1. **Run it.** On your computer with one `docker run` command, or on a server for your team. See [Install](#install).
2. **Connect your agent.** Copy the setup command from **Integrations → Agent setup** for Claude Code or Codex, or add the MCP endpoint to any Streamable HTTP client.
3. **Hand over the work.** Ask *“Take the next task in my project”*. The agent plans, works, reports issues it finds and closes the task with notes you can read.

<table>
  <tr>
    <td width="50%"><img src="docs/images/task-light.png" alt="A task with an acceptance checklist and a note left by Claude"></td>
    <td width="50%"><img src="docs/images/mcp-dark.png" alt="The Integrations page with the MCP self-check and the call log of Claude and Codex"></td>
  </tr>
  <tr>
    <td align="center">A task with its acceptance checklist and the agent's note</td>
    <td align="center">MCP self-check and a live log of every agent call</td>
  </tr>
</table>

## Install

Choose one of two installations:

| | [Local with Docker](#local-install-with-docker) | [Self-hosted](#self-hosted-install) |
|---|---|---|
| For | You, on your own computer | You and your team, on a server |
| Sign-in | None | Accounts with passwords, private workspaces |
| Address | `http://localhost:7777` | Your domain over HTTPS |
| Storage | SQLite in `./data` | SQLite in `./data` or PostgreSQL |

Either way, the last step is the same: connect your agent and check that its first call reaches the board through MCP.

### Install with your agent

Copy this prompt into Claude Code, Codex or another agent that can run commands. The agent asks which installation you want, follows this README and stops at the steps only you can do, such as approving access in the browser.

```text
Install Plandillo for me and connect yourself to it. Plandillo is a task board
with an MCP server: https://github.com/huntly-digital/plandillo

1. Read the README, docs/hosting.md and docs/agents.md from that repository
   before you run anything.
2. Ask me which installation I want and wait for my answer:
   - Local with Docker: only me, on this computer, at http://localhost:7777.
   - Self-hosted: several people on a server behind HTTPS. Ask for the domain.
3. Install it with the commands from the README section for that option.
   Keep port 7777 bound to 127.0.0.1 and never publish it without HTTPS.
4. Hand the browser steps to me:
   - Local: I open http://localhost:7777 and enter my name.
   - Self-hosted: I create the first account right away, since it becomes the
     administrator, and save the recovery code.
5. Connect yourself with the README section "Connecting agents (MCP)". Tell me
   when to approve access in the browser. If sign-in does not start, run the
   login command for your client (codex mcp login plandillo or
   claude mcp login plandillo; Claude Code before 2.1.186 signs in through /mcp).
6. Check through MCP, not the REST API: call list_projects over your plandillo
   MCP connection. Integrations -> Agent setup -> "Check the connection" must
   show your successful call. If the call fails, stop and tell me. Never write
   to the board through the REST API: entries made there carry my name, not yours.
7. Report the board address, where the data lives, how to update it and what
   is left for me to do.
```

### Local install with Docker

For one person on one computer. There is no sign-in: anyone who can open `localhost:7777` on this machine sees the board. With [Docker](https://docs.docker.com/get-docker/) installed, run these commands in the directory where you want to keep your tasks:

```sh
mkdir -p -m 700 data
docker run -d --name plandillo --user "$(id -u):$(id -g)" --pull=always \
  -p 127.0.0.1:7777:7777 -v "$PWD/data:/data" --restart unless-stopped \
  ghcr.io/huntly-digital/plandillo:latest
```

Open <http://localhost:7777>, enter your name and create your first project. The board is stored in SQLite under `./data`, with a daily backup in `./data/backups`. The interface is available in English, Russian and Ukrainian. Then [connect your agent](#connecting-agents-mcp).

The [installation guide](docs/hosting.md#quick-start) covers updates, native binaries for Linux, macOS and Windows, and Code Mode, which needs `compose.local.yml`.

### Self-hosted install

For a team on a server. Everyone signs in with a username and password and gets private workspaces with their own MCP tokens. You need a server with Docker, a domain for Plandillo alone and an HTTPS reverse proxy such as Caddy or nginx.

```sh
mkdir plandillo && cd plandillo
curl -fsSLO https://raw.githubusercontent.com/huntly-digital/plandillo/main/compose.selfhost.yml
curl -fsSLO https://raw.githubusercontent.com/huntly-digital/plandillo/main/compose.image.yml
mkdir -p -m 700 data
umask 077
printf 'COMPOSE_FILE=compose.selfhost.yml:compose.image.yml\nPLANDILLO_UID=%s\nPLANDILLO_GID=%s\nPLANDILLO_ALLOWED_HOSTS=planner.example.com\n' "$(id -u)" "$(id -g)" > .env
docker compose up -d
```

This runs the published image (Intel/AMD and ARM64, including a Raspberry Pi with a 64-bit system) and needs Docker Compose 2.24.4 or newer. To build from source instead, see [Compose: published image or source](docs/hosting.md#compose-published-image-or-source).

1. Replace `planner.example.com` with your domain. The Compose files run selfhost mode with SQLite and an isolated Code Mode worker, on `127.0.0.1:7777` only.
2. Point the HTTPS proxy at `127.0.0.1:7777` and add its address to `PLANDILLO_TRUSTED_PROXIES` in `.env`. Do not open port 7777 to the internet: without HTTPS, passwords and session cookies travel in clear text.
3. Open your domain and create the first account **right away**. It becomes the administrator, and until then anyone who reaches the server can claim it. Save the one-time recovery code: there is no email reset.
4. Invite people in **Settings → Registration** (invitation only is the default). Then each person [connects their agent](#connecting-agents-mcp) to their own workspace.

The [self-hosting guide](docs/hosting.md#self-host) covers proxy settings, PostgreSQL, passkeys, backups and restore. The landing at plandillo.dev is deployed on Vercel; see the [Vercel guide](docs/vercel.md).

## Connecting agents (MCP)

### Install skills and connect your board

Open **Integrations → Agent setup**, select **Codex** or **Claude Code**, and choose **Skills + MCP for this board**. Copy the command into a terminal; on Windows set **System** to PowerShell first. It installs the Plandillo skills and registers the selected endpoint in that client. Choose your workspace when the browser opens and approve access. If sign-in does not start automatically, run the login command printed by the installer. The client stays signed in until you disconnect it, or for the term set in **Integrations → Access**.

For the default local board, the Codex command is:

```sh
curl -fsSL http://localhost:7777/api/mcp/install.sh | PLANDILLO_CLIENT=codex PLANDILLO_URL=http://localhost:7777/mcp sh
```

Use `PLANDILLO_CLIENT=claude-code` for Claude Code. For self-hosting or Code Mode, copy the command from your running board so it uses the right URL. **MCP only** shows the configuration for clients that already have the skills, including Claude Desktop and other Streamable HTTP clients.

<details>
<summary><strong>Install a plugin from GitHub</strong></summary>

The native plugin bundles the Plandillo skills and an MCP connection to a local board at `http://localhost:7777/mcp`. For a self-hosted board, start Claude Code with `PLANDILLO_URL=https://your-host/mcp`; in Codex, use the board installer above, since Codex keeps the plugin's address fixed. Details are in [Board address for the plugins](docs/agents.md#board-address-for-the-plugins). The public GitHub repository serves as the marketplace for personal and team installations. Choose the commands for your client.

**Codex**

```sh
codex plugin marketplace add huntly-digital/plandillo
codex plugin add plandillo@huntly-digital
```

**Claude Code**

```sh
claude plugin marketplace add huntly-digital/plandillo
claude plugin install plandillo@huntly-digital
```

Start a new client session, select the Plandillo connection in the MCP settings and approve access in your browser. Ask *“Which projects are in my workspace?”* to verify the connection.

</details>

<details>
<summary><strong>Install just the skills</strong></summary>

Run this in the project directory with Node.js installed. It downloads the workflow, tool reference and setup guide directly from the public GitHub repository. You can specify either agent or both.

```sh
npx skills add huntly-digital/plandillo --skill plandillo plandillo-reference plandillo-setup plandillo-infographics --agent codex claude-code
```

You can also download individual files from **Integrations → Download individual skills**. To give the agent access to your tasks, choose **MCP only** in the same screen.

</details>

More examples and the full tool list: [Agent setup](docs/agents.md).

### Without MCP: plandillo-cli

Terminal agents, scripts and CI can call the same tools with `plandillo-cli` (`plandillo-cli get_today`, `plandillo-cli get_task --id APP-24`). Install it from your board: **Integrations → Agent setup → Terminal: plandillo-cli** copies a command such as

```sh
curl -fsSL https://plans.example.com/api/cli/install.sh | PLANDILLO_URL=https://plans.example.com sh
```

(PowerShell: `install.ps1`). It downloads the latest release, checks its checksum and signs in to that board. With Homebrew:

```sh
brew install huntly-digital/tap/plandillo-cli
plandillo-cli login https://plans.example.com
```

`brew upgrade plandillo-cli` updates it. `plandillo-cli skills update` keeps the agent skills in step with the CLI. Scoop, winget and Linux packages are planned. More in [the CLI guide](docs/cli.md).

## Documentation

- [Using the planner](docs/planner.md) — plan your day, organize a project board, and keep notes and wiki pages alongside tasks.
- [Installation and hosting](docs/hosting.md) — Docker, native binaries, configuration, updates and troubleshooting.
- [Agent setup](docs/agents.md) — MCP and Code Mode, skills, plugins and the tool reference.
- [plandillo-cli](docs/cli.md) — the board's tools from a shell, a script or CI: install, sign in, verify a download.

## Development

The planner and its public website share this repository. Use the [development guide](docs/development/README.md) to build the app, run tests and find your way around the code. The [REST API reference](docs/development/rest-api.md) lists the HTTP endpoints. The [landing page guide](landing/README.md) covers the site for `plandillo.dev`.

Plandillo is maintained by [Huntly Digital](https://github.com/huntly-digital) and released under the [MIT License](LICENSE). To take part, read the [contributing guide](CONTRIBUTING.md) and [Code of Conduct](CODE_OF_CONDUCT.md). To report a vulnerability, follow the [security policy](SECURITY.md).
