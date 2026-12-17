package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

type duplicateOptions struct {
	legacy, instructions, job, settings, skills, memory, avatar bool
	folder                                                      string
}

func parseDuplicateOptions(body map[string]json.RawMessage) (duplicateOptions, *ConfigIssue) {
	var opts duplicateOptions
	raw, present := body["copy"]
	if !present {
		// Older clients send only a name and expect the original table and persona.
		opts.legacy, opts.instructions, opts.settings = true, true, true
	} else {
		var items []string
		if json.Unmarshal(raw, &items) != nil || items == nil {
			return opts, &ConfigIssue{Key: "copy", Message: "copy must be a list of options"}
		}
		for _, item := range items {
			switch item {
			case "instructions":
				opts.instructions = true
			case "job":
				opts.job = true
			case "settings":
				opts.settings = true
			case "skills":
				opts.skills = true
			case "memory":
				opts.memory = true
			case "avatar":
				opts.avatar = true
			default:
				return opts, &ConfigIssue{Key: "copy", Message: "unknown copy option"}
			}
		}
	}
	folder, present, err := agentStringField(body, "folder")
	if err != nil || (present && folder != "separate" && folder != "shared") {
		return opts, &ConfigIssue{Key: "folder", Message: "folder must be separate or shared"}
	}
	opts.folder = folder
	return opts, nil
}

// Only adjust an opening self-introduction. Other mentions may refer to the
// original agent, for example in delegation instructions.
func duplicateInstructions(text, oldName, oldID, newName string) string {
	for _, prefix := range []string{"You are ", "Your name is ", "Kamu adalah ", "Nama kamu "} {
		for _, old := range []string{oldName, oldID, "{{name}}"} {
			if rest, ok := strings.CutPrefix(text, prefix+old); ok &&
				(rest == "" || strings.ContainsAny(rest[:1], ",.!\r\n")) {
				return prefix + newName + rest
			}
		}
	}
	return text
}

func copyAgentFile(src, dst string) error {
	info, err := os.Lstat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &os.PathError{Op: "copy", Path: src, Err: os.ErrInvalid}
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return webfiles.AtomicWriteMode(dst, data, 0o600)
}

// Skills can include reference files and executable helpers. Copy regular
// files only, never links back into the source home or pending proposals.
func copyAgentSkill(src, dst string) error {
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dst, path)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		in, err := root.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600|info.Mode()&0o100)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}

func (opts duplicateOptions) writeHome(home, source, name, persona string) error {
	src, dst := agenthome.Paths(home, source), agenthome.Paths(home, name)
	if err := webfiles.AtomicWriteMode(dst.Agent, []byte(persona), 0o600); err != nil {
		return err
	}
	for _, file := range []struct {
		selected bool
		from, to string
	}{
		{opts.job, src.Job, dst.Job},
		{opts.memory, src.Memory, dst.Memory},
		{opts.avatar, src.Avatar, dst.Avatar},
	} {
		if file.selected {
			if err := copyAgentFile(file.from, file.to); err != nil {
				return err
			}
		}
	}
	if opts.skills {
		dir := agenthome.AgentSkillsDir(home, source)
		skills, invalid := agenthome.ReadSkills(dir, "agent")
		for _, problem := range invalid {
			if problem.Path == dir {
				return problem.Err
			}
		}
		for _, skill := range skills {
			if err := copyAgentSkill(skill.Dir, filepath.Join(agenthome.AgentSkillsDir(home, name), skill.Name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (opts duplicateOptions) prepare(home, sourceName, name string, source, defaults agentRecord, displayName string) (agentRecord, string, error) {
	record := source
	if !opts.settings {
		tpl, _ := agenthome.LookupTemplate("assistant")
		record = agentRecord{Provider: defaults.Provider, Model: defaults.Model, Tools: tpl.Tools,
			Permission: "ask", Color: source.Color, Title: source.Title, Description: source.Description}
	}
	record.DisplayName = displayName
	if !opts.legacy && !opts.job {
		record.Title, record.Description = "", ""
	}
	if opts.skills || opts.legacy {
		record.Skills = source.Skills
	} else {
		record.Skills = nil
	}
	switch {
	case opts.folder == "shared":
		record.Workspace = cmp.Or(source.Workspace, filepath.Join(home, "workspaces", sourceName))
	case opts.folder == "separate" || !opts.legacy:
		record.Workspace = ""
	}

	label := cmp.Or(displayName, name)
	if !opts.instructions {
		record.PromptFile = ""
		tpl, _ := agenthome.LookupTemplate("assistant")
		persona, err := tpl.Persona(label)
		return record, persona, err
	}
	record.PromptFile = source.PromptFile
	data, err := os.ReadFile(agenthome.Paths(home, sourceName).Agent)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return record, "", err
	}
	persona := string(data)
	if !opts.legacy {
		persona = duplicateInstructions(persona, cmp.Or(source.DisplayName, sourceName), sourceName, label)
	}
	return record, persona, nil
}
