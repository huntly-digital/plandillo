# Connecting your AI agent

Connect Codex, Claude Code or another OAuth-capable Streamable HTTP client using just the server URL.

1. In **Integrations**, select your client under **Agent setup**. For a standalone connection choose **MCP only**, select **MCP** or **Code Mode** and copy the configuration. The local MCP URL is `http://localhost:7777/mcp`. On a hosted installation use its HTTPS URL.
2. Codex can open the sign-in page when you add the server. Use `codex mcp login plandillo` if needed. For Claude Code run `claude mcp login plandillo`. Claude Code before 2.1.186 has no such command: run `claude`, enter `/mcp`, pick `plandillo`, then **Authenticate**. Start a new session after signing in so the tools appear. For a plugin-managed connection, select its server in the client's MCP settings.
3. Sign in to Plandillo if prompted, select the workspace and approve the requested access. Clear the write checkbox to allow reads only. The client stays signed in until you disconnect it, or for the term set in **Integrations → Access**.
4. Ask “What’s on my board today?” and check the workspace call log. To disconnect one client, open **Integrations → Connected apps** in that workspace.

For a local board, authorize using a loopback address on the machine running Plandillo. A remote client must be able to reach the HTTPS installation. For a script or a client that only supports static credentials, copy the workspace token from **Integrations** into its secret settings and send `Authorization: Bearer <TOKEN>`; on a selfhost server, showing or rotating the token asks for your account password. Rotating this token also requires OAuth clients for that workspace to authorize again and stops calls still running with the old token.

<p align="center">
  <img src="images/mcp-dark.png" alt="Integrations showing the server address, masked token and access mode" width="820">
</p>

## Connecting remotely

When the client runs on another machine (over SSH, on a server) and you approve in a browser elsewhere, such as on your phone, the last step fails: after you approve, the browser is sent to `localhost` or `127.0.0.1`, which is now the phone and not the machine where the client is waiting. The page does not load, but its address holds the answer. Carry it over by hand:

1. Start the sign-in without a browser, in an interactive terminal (`ssh -t` if you pass the command to `ssh`):
   - Claude Code: `claude mcp login plandillo --no-browser`
   - Codex: `codex mcp login plandillo --no-browser`
   - `plandillo-cli login https://plans.example.com`, which prints the address as well
2. Open the printed address on your phone or laptop, sign in to Plandillo and approve.
3. When the browser cannot open the `localhost` or `127.0.0.1` page, copy the **whole** address from the address bar, including everything after `?`.
4. In Claude Code and Codex, paste it at the prompt. `plandillo-cli` has no prompt: while it waits, open a second shell on the same machine and run `curl '<address>'`, with the quotes. With `--code` it asks twice, so repeat the steps for the second address.

The address contains a one-time code that expires in five minutes. Send it only to your own machine, and start again if it expired.

The board must be open to that browser at the same address the client uses, so this works with a hosted HTTPS board. A local board on `localhost:7777` accepts approval only from the machine it runs on; forward its port with `ssh -L 7777:127.0.0.1:7777 user@machine` and approve in a browser on the computer where you ran `ssh`. To skip the browser, use the workspace token as described above, or [`plandillo-cli login --with-token`](cli.md#sign-in).

## Try a shared task

Open a project in the web UI and connect a client using **Integrations**. Try these requests with your connected agent. For the last two, enable write access in **Integrations**.

- “Find the release checklist in my project. If it exists, show me the outstanding steps.” The agent searches and reads the task before making a change.
- “Add a task to review mobile navigation tomorrow, with a checklist for the menu and keyboard focus.” Open the new card to see its planned date and description.
- “Add the test results to that task. Mark it done if the checks passed.” The note and status appear in the same card, along with the name of the agent that changed it.

## Code Mode

[Start the isolated worker](hosting.md#code-mode-worker) to enable Code Mode.

At `/mcp/code`, the agent authorizes that endpoint separately and
sees one tool, `code`, after [Cloudflare's Code Mode](https://developers.cloudflare.com/agents/tools/codemode/): it
writes JavaScript that calls the 20 tools as `await codemode.get_today({})`, loops and filters inside Plandillo, and gets
back only the result. That saves round trips and context on big jobs (triage, bulk moves, reports). The code runs in
an embedded sandbox with no network or files, for at most 30 seconds and 100 tool calls; access mode, tool switches
and the call log apply to every call it makes. Pick MCP or Code Mode on the **Integrations** tab: the address, the
configs and the install command follow. How it works inside: [Integration internals](integrations.md).

## Without MCP: plandillo-cli

An agent that only has a shell, a script or CI can call the same tools with `plandillo-cli`: `plandillo-cli get_today`, `plandillo-cli get_task --id TRK-07`, `plandillo-cli create_tasks @tasks.json`. It talks to the board's `/mcp`, so access mode, tool switches, the call log and attribution (`--agent` or `PLANDILLO_AGENT`) apply as for MCP. Install it from **Integrations → Agent setup → Terminal: plandillo-cli**: the board's script (`/api/cli/install.sh`, or `/api/cli/install.ps1` in PowerShell) downloads the latest release, checks its checksum and signs in to that board; run it again to update. With Homebrew, `brew install huntly-digital/tap/plandillo-cli` installs it (then sign in with `plandillo-cli login`) and `brew upgrade plandillo-cli` updates it; Scoop, winget and Linux packages are planned. Developers can also run `make cli`. `plandillo-cli skills` tells when the installed skills are older than the CLI, and `plandillo-cli skills update` refreshes them. Sign in again with `plandillo-cli login https://plans.example.com` (or `--with-token` from stdin) and check with `plandillo-cli status`. The `plandillo` skill tells the agent to use it when no MCP tools are connected; commands and exit codes are in `plandillo-reference`. The [CLI guide](cli.md) covers install, sign-in and verifying a download.

## Install agent skills

Choose one method per client. For a new board, **Integrations → Agent setup → Skills + MCP for this board** installs all Plandillo skills and registers MCP in the selected CLI. Pick **Windows (PowerShell)** under **System** for the PowerShell command. The script runs locally. Follow the printed login instructions to authorize in the browser.

The native plugins include the Plandillo skills and an MCP connection to a local board at `http://localhost:7777/mcp`. Claude Code reads `PLANDILLO_URL` for another address, for example `PLANDILLO_URL=https://plans.example.com/mcp claude`; Codex keeps the local address. For a self-hosted board in Codex, or for Code Mode, install the skills and register the URL from that board’s **Integrations** tab. The skills.sh command installs the instructions only.

### skills.sh

Run this in the project where you want the skills. Select one or both agents. Add `-g` for a personal installation.

```sh
npx skills add huntly-digital/plandillo --skill plandillo plandillo-reference plandillo-setup plandillo-infographics --agent codex claude-code
```

The CLI reads the named skills from the public repository. You can also download their files directly under **Integrations → Download individual skills**.

### Codex plugin

```sh
codex plugin marketplace add huntly-digital/plandillo
codex plugin add plandillo@huntly-digital
```

**Open a task in Codex.** Set the project's repository in **Project settings → General** (`owner/name` on GitHub, `https://…` or `git@…`; no credentials). Task cards of that project then show **Open in Codex**. It opens the Codex desktop app's documented [`codex://new` link](https://learn.chatgpt.com/docs/reference/commands) with `originUrl` set to the repository, so Codex picks the open workspace with that Git remote, and a prefilled message. The message names the task ID and the card link and asks the agent to read exactly that task with `get_task`, follow the `plandillo` skill and move the task to the active status with `move_tasks` when it starts. Codex does not send it on its own: check and send it yourself. The link needs the Codex app on this computer, with the repository open as a workspace and this board connected over MCP. Without the app the link does nothing.

**Run a task in Codex with one click.** **Run in Codex**, next to it, does not need the app in front of you, so it works from a phone too: it queues the task, and `plandillo-cli runner` on your computer claims it, starts a Codex thread in the repository's local checkout and sends a message asking Codex to read the task with `get_task` and follow the `plandillo` skill. The board writes that message itself from a fixed template with the task code (in the interface language: Russian, English or Ukrainian); the browser cannot send its own text, so a stolen board session can start Codex on a task but never tell it what to do. The runner keeps an outbound connection to the board (it long-polls `/api/runner/claim`); the board never connects to the computer. It talks to Codex through the [Codex App Server](https://learn.chatgpt.com/docs/app-server): it starts `codex app-server` (JSON-RPC over stdio) for each launch, sends `initialize` and `initialized`, creates the thread with `thread/start` (`cwd` = the checkout, `approvalPolicy` `never` and `sandbox` `workspace-write` by default), sends the message with `turn/start` and waits for `turn/completed`. The card shows queued, claimed, running, done or failed; **Open chat** opens [`codex://threads/<id>`](https://learn.chatgpt.com/docs/reference/commands). A repeated click returns the open launch instead of a second thread, **Cancel** works while it is queued, and a launch no runner claims within 15 minutes expires. The runner authenticates with its own token (**Integrations → Run in Codex from your computer**), which only claims and reports launches of its workspace. Nobody is at the computer to approve anything, so by default Codex runs with approval policy `never`: it runs commands and edits files inside the `workspace-write` sandbox (it may write only inside the checkout) without asking, and anything that would need your approval fails instead. The runner also refuses every approval request Codex sends. `approval_policy` and `sandbox` in `runner.json` change this; the Codex chat itself, opened with **Open chat**, is where you review what it did. Setup, `runner.json` and troubleshooting: the `plandillo-setup` skill.

### Claude Code plugin

```sh
claude plugin marketplace add huntly-digital/plandillo
claude plugin install plandillo@huntly-digital
```

To test an unreleased checkout, replace `huntly-digital/plandillo` in the **add source** command with the absolute path to the checkout. Use the same plugin ID. The native setup skill is available as `$plandillo:plandillo-setup` in Codex and `/plandillo:plandillo-setup` in Claude Code. Open a new client session and ask it to list your Plandillo projects. On Code Mode it calls `code` with `return await codemode.list_projects({})`. Check the workspace and agent label in the Integrations call log.

### Board address for the plugins

Both plugins connect to `http://localhost:7777/mcp`, the address of the one-command Docker install, so a local board needs no extra setup.

**Claude Code** expands `PLANDILLO_URL` in the plugin's MCP address. To use a self-hosted board, set it to that board's `/mcp` URL before you start Claude Code:

```sh
PLANDILLO_URL=https://plans.example.com/mcp claude
```

To keep the address for every session, add `export PLANDILLO_URL=https://plans.example.com/mcp` to your shell profile. Remove the variable to return to the local board. An empty value counts as set and breaks the address. For Code Mode, use the `/mcp/code` URL instead.

**Codex** does not expand variables in a plugin's MCP address, so its plugin always uses the local board. For a self-hosted board, open that board's **Integrations → Agent setup** and run **Skills + MCP for this board** for Codex.

Plugin 1.1.0 changed the default address from `https://app.plandillo.dev/mcp` to the local board. If you relied on the old default, set `PLANDILLO_URL` to your board's address.

### What the agent loads

| Skill | When the agent uses it |
|---|---|
| [plandillo](../skills/plandillo/SKILL.md) | Read the board or track a piece of work from its checklist to verified completion, record findings as it goes and offer the next task by priority. The server also sends this workflow as MCP instructions. |
| [plandillo-reference](../skills/plandillo-reference/SKILL.md) | Choose among the 20 MCP tools or `plandillo-cli` commands, construct arguments, resolve a conflict or recover from an uncertain write. |
| [plandillo-setup](../skills/plandillo-setup/SKILL.md) | Connect a client or `plandillo-cli`, install the skills, enable optional session reminders or diagnose missing tools. |
| [plandillo-infographics](../skills/plandillo-infographics/SKILL.md) | Lay out a wiki page, a readiness report or an HTML chart so the reader sees the state, the next step and the details they need. |

**Manual installation.** The Integrations tab offers Copy and Download for each SKILL.md. Put each file under its skill name in `~/.claude/skills/` or `~/.agents/skills/` (Codex). The server also serves them at `/api/mcp/skill/<name>` and its installers at `/api/mcp/install.sh` and `/api/mcp/install.ps1`. For authenticated self-hosted downloads use the signed-in UI.

**Optional hooks.** The setup skill and Integrations tab provide the same SessionStart and Stop configuration. It calls `plandillo-cli hook session-start` and `plandillo-cli hook stop`, so it works on macOS, Linux and Windows once the CLI is installed. Install it separately if you want a reminder before the agent finishes a turn. The Stop hook asks only when the turn edited files, committed or opened a pull request for a named card (an ID such as `TRK-07` in your request, the commit or the answer) and wrote nothing to the board.

## Tools

There are 20 tools. Tasks are referred to by ID (`TRK-07`) in responses, `project` accepts a key, a slug or an id, and a
status is given by its key.

| Read | Write |
|---|---|
| `list_projects`, `get_board`, `get_today`, `get_task`, `search`, `list_pages`, `read_page`, `read_html`, `read_image` (a screenshot or photo attached to a task, by an image ID from `get_task`) | `create_project` (optionally with its own `statuses`), `set_statuses` (a project's columns in board order; a deleted status with tasks needs `move_to`), `create_tasks` (up to 100 at a time, epics with subtasks via `ref`/`parent_ref`, idempotent by `external_id`), `update_task`, `move_tasks` (up to 100 IDs, unchanged tasks are skipped; closing an open issue needs `reason`), `add_note`, `report_issue`, `publish_html`, `write_page`, `append_to_page`, `carry_over`, `delete_tasks` (up to 100 IDs) |

- `read_image` returns the image as MCP image content after a one-line JSON header (`id`, `type`, `bytes`). It is a read
  tool, so a read-only agent can look at the screenshot of a bug. In Code Mode `codemode.read_image()` returns the header
  and the image is attached to the result of the `code` call; `plandillo-cli read_image` prints only the header.
- `delete_tasks` is **off** by default. It only moves tasks to the trash; the owner empties the trash in the UI.
- A task in the trash, or in a project in the trash, is `not_found` for every tool until the owner restores it. A
  `create_tasks` item whose `external_id` belongs to such a task returns `conflict` instead of updating it.
- Wiki: `write_page` creates a page or replaces its whole body (pass the `updated_at` from `read_page` as `expected_updated_at`;
  a newer edit by the owner returns `conflict`), `append_to_page` adds to the end. There is no delete tool: the owner deletes
  pages in the UI.
- Read-only mode keeps only the read tools; writes return `forbidden`. A disabled tool is hidden from `tools/list`, and
  calling it by name returns `tool_disabled`.
- Every call is logged (tool, short arguments, duration, result). The log is kept for 7 days.
- The agent name shown on notes, history and the call log is the label the client declares (`--agent`, the MCP client
  name); Plandillo does not verify it. `report_issue` counts an observation once per issue whatever label sends it, so
  the number of observations is not a count of independent agents.
- An unknown area on a task creates a project label automatically. `create_tasks` and `update_task` accept values for custom
  fields by name (`custom`).
