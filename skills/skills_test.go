package skills

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"plandillo/internal/toolcatalog"
)

func TestReferenceCoversToolCatalogue(t *testing.T) {
	reference, _ := Get("plandillo-reference")
	for _, tool := range toolcatalog.MCPTools {
		if !strings.Contains(reference, "\n| `"+tool.Name+"` |") {
			t.Errorf("reference has no tool entry for %s", tool.Name)
		}
	}
}

func TestCodexPluginLoadsEmbeddedSkillDirectories(t *testing.T) {
	data, err := os.ReadFile(".codex-plugin/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Skills []string `json:"skills"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(all, "plandillo*/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, file := range files {
		want = append(want, "./"+strings.TrimSuffix(file, "/SKILL.md"))
	}
	slices.Sort(manifest.Skills)
	if !slices.Equal(manifest.Skills, want) {
		t.Errorf("Codex skill directories %v, want %v", manifest.Skills, want)
	}
}

func TestPluginsConnectToALocalBoard(t *testing.T) {
	read := func(name string, v any) {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var codex, claude struct {
		Version string `json:"version"`
		MCP     string `json:"mcpServers"`
	}
	read(".codex-plugin/plugin.json", &codex)
	read(".claude-plugin/plugin.json", &claude)
	if codex.Version != claude.Version {
		t.Errorf("plugin versions differ: Codex %s, Claude %s", codex.Version, claude.Version)
	}
	// Claude Code expands PLANDILLO_URL for a self-hosted board; Codex does not expand variables in a URL.
	for file, want := range map[string]string{
		".mcp.json": "${PLANDILLO_URL:-http://localhost:7777/mcp}",
		codex.MCP:   "http://localhost:7777/mcp",
	} {
		var config struct {
			Servers map[string]struct {
				URL string `json:"url"`
			} `json:"mcpServers"`
		}
		read(file, &config)
		if got := config.Servers["plandillo"].URL; got != want {
			t.Errorf("%s: plandillo url %q, want %q", file, got, want)
		}
	}
}

// Runs the generated installer against fake clients and a throwaway HOME: every skill must land byte for byte
// (the heredoc must not expand $ or backticks) and the MCP server must be registered by URL for browser sign-in.
func TestInstallScriptWritesSkillsAndRegistersServer(t *testing.T) {
	dir := t.TempDir()
	bin, home, log := filepath.Join(dir, "bin"), filepath.Join(dir, "home"), filepath.Join(dir, "calls")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	for _, client := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, client), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(script, []byte(InstallScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	endpoint := "http://127.0.0.1:7777/mcp/code?route=x"
	cmd := exec.Command("sh", script)
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "PLANDILLO_URL=" + endpoint}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	files, _ := fs.Glob(all, "plandillo*/SKILL.md")
	for _, f := range files {
		name := filepath.Dir(f)
		want, _ := Get(name)
		for _, clientSkills := range []string{".claude/skills", ".agents/skills"} {
			got, err := os.ReadFile(filepath.Join(home, clientSkills, name, "SKILL.md"))
			if err != nil || strings.TrimRight(string(got), "\n") != strings.TrimRight(want, "\n") {
				t.Errorf("skill %s not installed intact in %s: %v", name, clientSkills, err)
			}
		}
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "mcp add --scope user --transport http plandillo "+endpoint+"\n") ||
		!strings.Contains(string(calls), "mcp add plandillo --url "+endpoint+"\n") || strings.Contains(string(calls), "Bearer") {
		t.Fatalf("expected URL-only registration for both clients:\n%s", calls)
	}
}

func TestInstallerOnlyUpdatesSelectedClient(t *testing.T) {
	for _, selected := range []string{"codex", "claude-code"} {
		t.Run(selected, func(t *testing.T) {
			dir := t.TempDir()
			for _, cli := range []string{"codex", "claude"} {
				if err := os.WriteFile(filepath.Join(dir, cli), []byte("#!/bin/sh\necho "+cli+" \"$@\"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("sh")
			cmd.Stdin = strings.NewReader(InstallScript())
			cmd.Env = []string{"HOME=" + dir, "PATH=" + dir + ":/usr/bin:/bin", "PLANDILLO_CLIENT=" + selected, "PLANDILLO_URL=https://board.example/mcp/code"}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatal(err, string(out))
			}
			want, other := "codex", "claude"
			target, untouched := ".agents", ".claude"
			if selected == "claude-code" {
				want, other = other, want
				target, untouched = untouched, target
			}
			if !strings.Contains(string(out), want+" mcp add") || !strings.Contains(string(out), "https://board.example/mcp/code") || strings.Contains(string(out), other+" mcp ") {
				t.Fatalf("unexpected CLI calls: %s", out)
			}
			if _, err := os.Stat(filepath.Join(dir, target, "skills", "plandillo", "SKILL.md")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, untouched)); !os.IsNotExist(err) {
				t.Fatal("unselected client was modified")
			}
		})
	}
}

// Runs install.ps1 under pwsh as 'irm | iex' does (on the CI runner; skipped where PowerShell is missing), with fake
// clients whose "remove" fails as it does on a first install.
func TestInstallPs1WritesSkillsAndRegistersServer(t *testing.T) {
	script := InstallPs1()
	if strings.Contains(script, "#plandillo-skills#") || strings.Count(script, "\n'@") != len(Names()) {
		t.Fatal("a skill is missing from install.ps1 or ends its here-string early")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the fake clients are shell scripts; the ubuntu job runs this test under pwsh")
	}
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh is not installed")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	for _, cli := range []string{"codex", "claude"} {
		fake := "#!/bin/sh\necho \"" + cli + " $*\" >> " + log + "\nif [ \"$2\" = remove ]; then echo none >&2; exit 1; fi\n"
		if err := os.WriteFile(filepath.Join(dir, cli), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "install.ps1")
	if err := os.WriteFile(file, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(client string) (string, error) {
		cmd := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-Command", "Get-Content -Raw '"+file+"' | Invoke-Expression")
		cmd.Env = append(os.Environ(), "HOME="+dir, "PATH="+dir+":"+os.Getenv("PATH"), "PLANDILLO_CLIENT="+client, "PLANDILLO_URL=https://board.example/mcp")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("claude-code"); err != nil {
		t.Fatalf("install.ps1: %v\n%s", err, out)
	}
	for _, name := range Names() {
		want, _ := Get(name)
		got, err := os.ReadFile(filepath.Join(dir, ".claude", "skills", name, "SKILL.md"))
		if err != nil || strings.TrimRight(string(got), "\n") != strings.TrimRight(want, "\n") {
			t.Errorf("skill %s not installed intact: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents")); !os.IsNotExist(err) {
		t.Error("unselected client was modified")
	}
	if out, err := run("codex"); err != nil {
		t.Fatalf("install.ps1: %v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	want := "claude mcp remove plandillo --scope user\nclaude mcp add --scope user --transport http plandillo https://board.example/mcp\n" +
		"codex mcp remove plandillo\ncodex mcp add plandillo --url https://board.example/mcp\n"
	if string(calls) != want {
		t.Errorf("client calls:\n%s\nwant:\n%s", calls, want)
	}
	if out, err := run("cursor"); err == nil || !strings.Contains(out, "PLANDILLO_CLIENT must be") {
		t.Errorf("unknown client: %v\n%s", err, out)
	}
}

func TestInstallScriptFailsWithoutClient(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(script, []byte(InstallScript()), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", script)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "PLANDILLO_URL=x"}
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Neither claude nor codex") {
		t.Fatalf("want a failure naming the missing clients, got err=%v\n%s", err, out)
	}
}

// The hook configuration is copied by hand into the setup skill and the Integrations tab; both must stay identical.
func TestHookConfigMatchesIntegrations(t *testing.T) {
	setup, _ := Get("plandillo-setup")
	start := strings.Index(setup, "```json\n{\n  \"hooks\"")
	if start < 0 {
		t.Fatal("no hooks JSON in plandillo-setup")
	}
	block := setup[start+len("```json\n"):]
	block = block[:strings.Index(block, "\n```")]
	tsx, err := os.ReadFile("../web/src/McpAgent.tsx")
	if err != nil {
		t.Fatal(err)
	}
	ui := string(tsx)
	from := strings.Index(ui, "const HOOK = `") + len("const HOOK = `")
	ui = ui[from : from+strings.Index(ui[from:], "`")]
	if block != ui {
		t.Fatalf("hooks differ:\nskill:\n%s\nIntegrations:\n%s", block, ui)
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(block), &config); err != nil || !strings.Contains(block, "plandillo-cli hook stop") {
		t.Fatalf("hooks JSON: %v", err)
	}
}
