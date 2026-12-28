package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agenthook"
	"github.com/ridhomujizat/lana-harness/tools"
)

const memoryUsage = `lana memory init [--worktrees] [--subfolders] --readers codex,claude,agy,lana:assistant [--writers codex] <project-id>
lana memory status | import [--keep] <directory> | sync | search <query> | read <id> [offset]
lana memory sync on|off [--all]  (between linked laptops, for this project or all)
lana memory conflicts | resolve <id> <revision>
lana memory write  (JSON on stdin, use revision from read to edit or archive)
lana memory hooks install|remove claude|codex|agy
lana memory hook claude|codex|agy
lana memory mcp claude|codex|agy|cmd|omp|cursor|dsh`

var (
	memorySyncFirst = 20 * time.Second
	memorySyncEvery = 5 * time.Minute
)

func memoryClientName(name string) bool { return name == "claude" || name == "codex" || name == "agy" }

func memoryMCPClientName(name string) bool {
	switch name {
	case "claude", "codex", "agy", "cmd", "omp", "cursor", "dsh":
		return true
	}
	return false
}

func runMemorySync(ctx context.Context, home string) {
	timer := time.NewTimer(memorySyncFirst)
	defer timer.Stop()
	var prev sharedmemory.SyncResult
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		r, err := sharedmemory.Sync(ctx, home)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("memory sync", "imported", r.Imported, "updated", r.Updated, "unchanged", r.Unchanged, "kept", r.Kept, "invalid", r.Invalid, "sensitive", r.Sensitive, "error", err)
		} else if r != prev {
			slog.Info("memory sync", "imported", r.Imported, "updated", r.Updated, "unchanged", r.Unchanged, "kept", r.Kept, "invalid", r.Invalid, "sensitive", r.Sensitive)
		}
		prev = r
		timer.Reset(memorySyncEvery)
	}
}

func cmdMemory(args []string) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Println(memoryUsage)
		return 0
	}
	home, err := homeDir()
	if len(args) == 2 && args[0] == "hook" && memoryClientName(args[1]) {
		_ = json.NewEncoder(os.Stdout).Encode(memoryHook(os.Stdin, home, args[1]))
		return 0
	}
	if err != nil {
		return fail(err, 1)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fail(err, 1)
	}
	c := sharedmemory.Client{Home: home, Workspace: cwd, Reader: sharedmemory.Owner}
	if err := memoryCommand(c, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return fail(err, 1)
	}
	return 0
}

func memoryCommand(c sharedmemory.Client, args []string) error {
	usage := errors.New(memoryUsage)
	var text string
	var err error
	switch args[0] {
	case "init":
		flags := flag.NewFlagSet("memory init", flag.ContinueOnError)
		readers := flags.String("readers", "", "comma-separated clients or lana:<agent>")
		writers := flags.String("writers", "", "readers allowed to change notes")
		trees := flags.Bool("worktrees", false, "also allow Git worktrees of this main checkout")
		subfolders := flags.Bool("subfolders", false, "also accept any folder inside this workspace")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 1 || *readers == "" {
			return usage
		}
		p := sharedmemory.Project{ID: flags.Arg(0), Readers: strings.Split(*readers, ","), Worktrees: *trees, Subfolders: *subfolders}
		if *writers != "" {
			p.Writers = strings.Split(*writers, ",")
		}
		if err := sharedmemory.Bind(c.Home, c.Workspace, p); err != nil {
			return err
		}
		return memoryCommand(c, []string{"status"})
	case "status":
		if len(args) != 1 {
			return usage
		}
		p, err := c.Resolve()
		if err != nil {
			return err
		}
		notes, err := sharedmemory.Load(p.Directory)
		if err != nil {
			return err
		}
		imports := "none"
		if len(p.Imports) > 0 {
			imports = strings.Join(p.Imports, ",")
		}
		fmt.Printf("Directory  %s\nActive notes  %d\nReaders  %s\nWriters  %s\nGit worktrees  %t\nSubfolders  %t\nImport folders  %s\n", p.Directory, len(notes), strings.Join(p.Readers, ","), strings.Join(p.Writers, ","), p.Worktrees, p.Subfolders, imports)
		lines, err := sharedmemory.StatusLines(c.Home, p.ID)
		for _, line := range lines {
			fmt.Println("Sync  " + line)
		}
		return err
	case "import":
		flags := flag.NewFlagSet("memory import", flag.ContinueOnError)
		keep := flags.Bool("keep", false, "remember this folder for sync")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 1 {
			return usage
		}
		dir := flags.Arg(0)
		r, err := c.Import(dir)
		fmt.Printf("Imported %d, skipped %d duplicates, %d invalid, %d sensitive\n", r.Imported, r.Duplicate, r.Invalid, r.Sensitive)
		if err != nil {
			return err
		}
		if *keep {
			return sharedmemory.AddImport(c.Home, c.Workspace, dir)
		}
		return nil
	case "sync":
		if len(args) > 1 {
			return switchMemorySync(c, args[1:], usage)
		}
		r, err := sharedmemory.Sync(context.Background(), c.Home)
		fmt.Printf("Synced: imported %d, updated %d, unchanged %d, kept %d, invalid %d, sensitive %d\n", r.Imported, r.Updated, r.Unchanged, r.Kept, r.Invalid, r.Sensitive)
		return err
	case "conflicts":
		if len(args) != 1 {
			return usage
		}
		return printMemoryConflicts(c)
	case "resolve":
		if len(args) != 3 {
			return usage
		}
		return resolveMemoryConflict(c, args[1], args[2])
	case "read":
		if len(args) < 2 || len(args) > 3 {
			return usage
		}
		in := sharedmemory.ReadInput{ID: args[1]}
		if len(args) == 3 {
			in.Offset, err = strconv.Atoi(args[2])
			if err != nil {
				return err
			}
		}
		text, err = c.Read(in)
	case "search":
		if len(args) < 2 {
			return usage
		}
		text, err = c.Read(sharedmemory.ReadInput{Query: strings.Join(args[1:], " ")})
	case "write":
		if len(args) != 1 {
			return usage
		}
		raw, errRead := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if errRead != nil {
			return errRead
		}
		text, err = (tools.SharedMemoryTool{Write: true}).Run(c, raw)
	case "hooks":
		if len(args) != 3 || !memoryClientName(args[2]) || (args[1] != "install" && args[1] != "remove") {
			return usage
		}
		return configureMemoryHook(args[2], args[1] == "install")
	case "mcp":
		if len(args) != 2 || !memoryMCPClientName(args[1]) {
			return usage
		}
		c.Reader = args[1]
		return serveMemory(c)
	default:
		return usage
	}
	if err == nil {
		fmt.Println(text)
	}
	return err
}

func switchMemorySync(c sharedmemory.Client, args []string, usage error) error {
	if args[0] != "on" && args[0] != "off" || len(args) > 2 || len(args) == 2 && args[1] != "--all" {
		return usage
	}
	project, what := "", "all projects"
	if len(args) == 1 {
		p, err := c.Resolve()
		if err != nil {
			return err
		}
		if p.ID == "" {
			return errors.New("this catalog is not a Lana project and never leaves this laptop")
		}
		project, what = p.ID, p.ID
	}
	if err := sharedmemory.SetSync(c.Home, project, args[0] == "on"); err != nil {
		return err
	}
	fmt.Printf("Sync between laptops is %s for %s\n", args[0], what)
	return nil
}

func printMemoryConflicts(c sharedmemory.Client) error {
	p, err := c.Resolve()
	if err != nil {
		return err
	}
	if p.ID == "" {
		return nil
	}
	ids, err := sharedmemory.Conflicts(c.Home, p.ID)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		fmt.Println("No conflicts")
	}
	for _, id := range ids {
		versions, err := sharedmemory.ReadConflict(c.Home, p.ID, id)
		if err != nil {
			return err
		}
		fmt.Println(id)
		for _, v := range versions {
			mark := ""
			if v.Current {
				mark = " (in use)"
			}
			fmt.Printf("  %s  %s  %s%s  %s\n", v.Revision, v.DeviceName, v.Time.Local().Format("2006-01-02 15:04"), mark, v.Description)
		}
	}
	return nil
}

func resolveMemoryConflict(c sharedmemory.Client, id, keep string) error {
	p, err := c.Resolve()
	if err != nil {
		return err
	}
	id = strings.TrimSuffix(id, ".md")
	versions, err := sharedmemory.ReadConflict(c.Home, p.ID, id)
	if err != nil {
		return err
	}
	if len(versions) == 0 {
		return errors.New("this note has no conflict")
	}
	var seen []string
	for _, v := range versions {
		seen = append(seen, v.Revision)
	}
	// The daemon's own name for this laptop is already in the sync data.
	if err := sharedmemory.ResolveConflict(c.Home, p.ID, id, keep, seen, sharedmemory.Device{}); err != nil {
		return err
	}
	fmt.Println("Kept " + keep + " of " + id)
	return nil
}

func configureMemoryHook(reader string, install bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	var path string
	switch reader {
	case "claude":
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".claude")
		}
		path = filepath.Join(dir, "settings.json")
	case "codex":
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".codex")
		}
		path = filepath.Join(dir, "hooks.json")
	case "agy":
		path = filepath.Join(agenthook.AgyConfigDir(home), "hooks.json")
	}
	changed, err := agenthook.Memory(path, bin, reader, install)
	if err == nil {
		fmt.Printf("Hook file %s (changed %t)\n", path, changed)
	}
	return err
}

// Empty output objects let a missing or unreadable catalog fail open. Agy
// sends PreInvocation for model calls inside the tool loop too.
func memoryHook(in io.Reader, home, reader string) any {
	var event struct {
		Session        string   `json:"session_id"`
		Conversation   string   `json:"conversationId"`
		Cwd            string   `json:"cwd"`
		Event          string   `json:"hook_event_name"`
		Prompt         string   `json:"prompt"`
		AgyEvent       string   `json:"hookEventName"`
		Invocation     *int     `json:"invocationNum"`
		LastInput      string   `json:"lastUserInput"`
		WorkspacePaths []string `json:"workspacePaths"`
	}
	empty := struct{}{}
	if err := json.NewDecoder(io.LimitReader(in, hookInputMax)).Decode(&event); err != nil {
		return empty
	}
	query := event.Prompt
	session := event.Session
	if reader == "agy" {
		session = event.Conversation
		if event.AgyEvent != "PreInvocation" || event.Invocation == nil || (*event.Invocation != 0 && session == "") || len(event.WorkspacePaths) > 1 {
			return empty
		}
		if event.Cwd == "" && len(event.WorkspacePaths) == 1 {
			event.Cwd = event.WorkspacePaths[0]
		}
		query = event.LastInput
	} else if event.Event != "UserPromptSubmit" {
		return empty
	}
	client := sharedmemory.Client{Home: home, Workspace: event.Cwd, Reader: reader}
	if os.Getenv("LANA_MEMORY_RECALL") == "off" {
		// The prompt of a project task already has the notes that fit it.
		if _, err := client.Resolve(); err != nil {
			return empty
		}
		return memoryAnswer(reader, client.Preferences())
	}
	text, err := client.Recall(query, session)
	if err != nil {
		return empty
	}
	return memoryAnswer(reader, text)
}

func memoryAnswer(reader, text string) any {
	if text == "" {
		return struct{}{}
	}
	if reader == "agy" {
		return agyInjectAnswer{InjectSteps: []agyInjectStep{{SystemMessage: agySystemMessage{SystemMessage: text}}}}
	}
	return hookOutput{HookSpecificOutput: hookSpecificOutput{HookEventName: "UserPromptSubmit", AdditionalContext: text}}
}
