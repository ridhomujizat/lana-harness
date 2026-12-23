package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agenthook"
	"github.com/ridhomujizat/lana-harness/tools"
)

const memoryUsage = `lana memory init [--worktrees] --readers codex,claude,agy,lana:assistant [--writers codex] <project-id>
lana memory status | import <directory> | search <query> | read <id> [offset]
lana memory write  (JSON on stdin, use revision from read to edit or archive)
lana memory hooks install|remove claude|codex|agy
lana memory hook claude|codex|agy
lana memory mcp claude|codex|agy`

func memoryClientName(name string) bool { return name == "claude" || name == "codex" || name == "agy" }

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
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 1 || *readers == "" {
			return usage
		}
		p := sharedmemory.Project{ID: flags.Arg(0), Readers: strings.Split(*readers, ","), Worktrees: *trees}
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
		fmt.Printf("Directory  %s\nActive notes  %d\nReaders  %s\nWriters  %s\nGit worktrees  %t\n", p.Directory, len(notes), strings.Join(p.Readers, ","), strings.Join(p.Writers, ","), p.Worktrees)
		return nil
	case "import":
		if len(args) != 2 {
			return usage
		}
		r, err := c.Import(args[1])
		fmt.Printf("Imported %d, skipped %d duplicates, %d invalid, %d sensitive\n", r.Imported, r.Duplicate, r.Invalid, r.Sensitive)
		return err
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
		if len(args) != 2 || !memoryClientName(args[1]) {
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
	text, err := (sharedmemory.Client{Home: home, Workspace: event.Cwd, Reader: reader}).Recall(query, session)
	if err != nil || text == "" {
		return empty
	}
	if reader == "agy" {
		return agyInjectAnswer{InjectSteps: []agyInjectStep{{SystemMessage: agySystemMessage{SystemMessage: text}}}}
	}
	return hookOutput{HookSpecificOutput: hookSpecificOutput{HookEventName: "UserPromptSubmit", AdditionalContext: text}}
}
