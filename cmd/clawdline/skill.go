package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/skills"
)

// `clawdline guide` and `clawdline skill`: the guide a session reads, and the
// stub that tells a session how to read it.
//
// The guide is compiled into this binary (package skills), so reading it
// needs no daemon, no network and no file on disk, and answers the same over
// SSH and on Linux or Windows. The stub is installed only when a person runs
// `clawdline skill install`: it replaces a file in their own assistant
// configuration, which is theirs to decide (design-guidelines DG-10).

func guideCommand(args []string) {
	os.Exit(printGuide(os.Stdout, os.Stderr, args))
}

// printGuide is the command, answering its exit status.
//
// `clawdline guide [lang]` is the core and a list of the other parts;
// `clawdline guide [lang] <part>` is one part; `clawdline guide [lang] all`
// is the whole guide (skills/sections.go says why it is not the default).
// `clawdline guide child` is the protocol every dispatched child follows,
// which its CHILD.md points at instead of carrying (orchestrator.ChildGuide).
func printGuide(stdout, stderr io.Writer, args []string) int {
	usage := cliCopy("entry", "skill_guide_usage", "usage: clawdline guide [lang] [part|all|refused <code>] [--since <hash>] | clawdline guide child | clawdline guide -list | clawdline guide -sections")
	var since string
	if len(args) >= 2 && args[len(args)-2] == "--since" {
		since = args[len(args)-1]
		args = args[:len(args)-2]
		if len(since) != 64 || strings.Trim(since, "0123456789abcdef") != "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
	}
	switch {
	case len(args) == 1 && args[0] == dispatchsvc.ChildGuideTopic && since == "":
		fmt.Fprint(stdout, dispatchsvc.ChildGuide())
		return 0
	case len(args) > 3:
		fmt.Fprintln(stderr, usage)
		return 2
	case len(args) == 1 && since == "" && (args[0] == "-list" || args[0] == "--list"):
		for _, t := range skills.Topics() {
			fmt.Fprintln(stdout, t)
		}
		return 0
	case len(args) == 1 && since == "" && (args[0] == "-sections" || args[0] == "--sections"):
		for _, name := range skills.SectionNames() {
			fmt.Fprintln(stdout, name)
		}
		return 0
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			fmt.Fprintln(stderr, usage)
			return 2
		}
	}
	lang, part := currentCLILanguage(), ""
	refused := false
	code := ""
	if len(args) == 2 && args[0] == "refused" {
		refused, code, args = true, args[1], nil
	} else if len(args) == 3 && args[1] == "refused" {
		lang, refused, code, args = args[0], true, args[2], nil
	} else if len(args) == 3 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch len(args) {
	case 1:
		if isGuideSection(args[0]) {
			part = args[0]
		} else {
			lang = args[0]
		}
	case 2:
		lang, part = args[0], args[1]
	}
	lang = guideTopic(lang)
	var text []byte
	var err error
	switch {
	case refused:
		_, text, err = skills.RefusedSection(lang, code)
	case part == "":
		text, err = skills.Core(lang)
	case part == "all":
		text, err = skills.Guide(lang)
	case part == "routes":
		text, err = skills.RouteCatalog(lang)
	case part == "capacity":
		text, err = skills.CapacityCatalog(lang)
	case part == "refusals":
		text, err = skills.RefusalCatalog(lang)
	default:
		text, err = skills.Section(lang, part)
	}
	if err != nil {
		fmt.Fprintln(stderr, "clawdline guide:", err)
		return 1
	}
	// Every printed guide text, the core included, opens with its own hash,
	// so a session that rereads it can ask for one line instead of the text.
	hash := fmt.Sprintf("%x", sha256.Sum256(text))
	if since == hash {
		fmt.Fprintf(stdout, cliCopy("entry", "skill_unchanged_s", "unchanged %s\n"), hash)
		return 0
	}
	fmt.Fprintf(stdout, "guide-version: %s\n", hash)
	_, _ = stdout.Write(text)
	return 0
}

func isGuideSection(v string) bool {
	if v == "all" || v == "routes" || v == "capacity" || v == "refusals" || v == dispatchsvc.ChildGuideTopic {
		return true
	}
	for _, t := range skills.SectionNames() {
		if t == v {
			return true
		}
	}
	return false
}

// guideTopic keeps command language selection separate from the guide's
// published topic names. Unsupported language tags read the English guide.
func guideTopic(language string) string {
	if language == "" {
		language = currentCLILanguage()
	}
	candidates := []string{language}
	switch language {
	case "zh-TW", "zh-Hant", "zh-Hant-TW":
		candidates = []string{"zh-Hant", "zh-TW"}
	case "zh-Hans-CN", "zh-CN":
		candidates = []string{"zh-Hans", "zh-CN"}
	}
	for _, candidate := range candidates {
		for _, topic := range skills.Topics() {
			if candidate == topic {
				return topic
			}
		}
	}
	return "en"
}

func skillCommand(args []string) {
	if len(args) < 1 || len(args) > 2 {
		skillUsage()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fail(fmt.Errorf(cliCopy("entry", "skill_no_home_directory", "no home directory: %w"), err))
	}
	paths := skillfile.Paths{Home: home, StateDir: config.Dir(), Foreign: foreignDirs()}
	switch args[0] {
	case "install":
		replace := false
		if len(args) == 2 {
			if args[1] != "--replace" {
				skillUsage()
			}
			replace = true
		}
		os.Exit(installSkill(os.Stdout, os.Stderr, paths, time.Now(), replace))
	case "uninstall":
		if len(args) != 1 {
			skillUsage()
		}
		os.Exit(uninstallSkill(os.Stdout, os.Stderr, paths))
	default:
		skillUsage()
	}
}

func skillUsage() {
	fmt.Fprintln(os.Stderr, cliCopy("entry", "skill_usage_clawdline_skill_install_uninstall", "usage: clawdline skill <install [--replace]|uninstall>"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "skill_install_dual_claude", "  install     write this build's stub to ~/.claude/skills/clawdline/SKILL.md (Claude Code) and"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "skill_install_codex_target", "              ~/.agents/skills/clawdline/SKILL.md (Codex), recording what was at each"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "skill_install_replace_flag", "              pass --replace to back up a locally modified skill file and update it"))
	fmt.Fprintln(os.Stderr, cliCopy("entry", "skill_uninstall_both", "  uninstall   put back what install recorded, at both"))
	os.Exit(2)
}

// installSkill installs the stub at every target, Claude Code's first. Each
// target has its own record, so one that is refused leaves the other as it
// went; the exit is 1 when any was refused.
func installSkill(stdout, stderr io.Writer, paths skillfile.Paths, now time.Time, replace bool) int {
	code := 0
	for _, target := range skillfile.Targets(paths) {
		var (
			done skillfile.Installation
			err  error
		)
		if replace {
			done, err = skillfile.InstallReplace(target, skills.Stub(), now)
		} else {
			done, err = skillfile.Install(target, skills.Stub(), now)
		}
		if err != nil {
			fmt.Fprintln(stderr, cliCopy("entry", "skill_install_error", "clawdline skill install:"), err)
			code = 1
			continue
		}
		switch done.Outcome {
		case skillfile.AlreadyCurrent:
			fmt.Fprintf(stdout, cliCopy("entry", "skill_already_installed_s_is_this_build", "Already installed: %s is this build's stub. Nothing was changed.\n"), done.Path)
			continue
		case skillfile.Updated:
			fmt.Fprintf(stdout, cliCopy("entry", "skill_updated_s_to_this_build_s", "Updated %s to this build's stub.\n"), done.Path)
			if done.BackupPath != "" {
				fmt.Fprintf(stdout, cliCopy("entry", "skill_replaced_backup_saved_at_s", "Backed up the modified file to %s.\n"), done.BackupPath)
			}
		default:
			fmt.Fprintf(stdout, cliCopy("entry", "skill_installed_this_build_s_stub_at", "Installed this build's stub at %s.\n"), done.Path)
		}
		fmt.Fprintf(stdout, cliCopy("entry", "skill_what_was_there_before_s_recorded", "What was there before: %s. Recorded in %s.\n"), describePrevious(done.Previous), done.RecordPath)
	}
	if code == 0 {
		fmt.Fprintln(stdout, cliCopy("entry", "skill_summary_both", "`clawdline skill uninstall` puts back what was there. Sessions started from now on load the new stub."))
	}
	return code
}

func uninstallSkill(stdout, stderr io.Writer, paths skillfile.Paths) int {
	code := 0
	for _, target := range skillfile.Targets(paths) {
		done, err := skillfile.Uninstall(target)
		if err != nil {
			fmt.Fprintln(stderr, cliCopy("entry", "skill_uninstall_error", "clawdline skill uninstall:"), err)
			code = 1
			continue
		}
		if !done.Recorded {
			fmt.Fprintf(stdout, cliCopy("entry", "skill_nothing_to_undo_there_is_no", "Nothing to undo: there is no install record at %s. %s was left as it is.\n"),
				done.RecordPath, done.Path)
			continue
		}
		fmt.Fprintf(stdout, cliCopy("entry", "skill_put_back_what_was_at_s", "Put back what was at %s before the install: %s. The record is removed.\n"),
			done.Path, describePrevious(done.Restored))
	}
	return code
}

// projectBinary keeps <state dir>/bin/clawdline the same bytes as this
// binary, which is the path the skill stub names.
func projectBinary(dir string) {
	self, err := os.Executable()
	if err != nil {
		log.Printf("skill: the stable binary was not updated: this binary cannot find itself: %v", err)
		return
	}
	done, err := skillfile.ProjectBinary(dir, self, foreignDirs()...)
	switch {
	case err != nil:
		log.Printf("skill: the stable binary at %s was not updated: %v", done.Path, err)
	case done.Changed:
		log.Printf("skill: the stable binary at %s is now this build (sha256 %s)", done.Path, done.SHA256)
	}
}

func describePrevious(p skillfile.Previous) string {
	switch p.Kind {
	case skillfile.KindSymlink:
		return cliCopy("entry", "skill_previous_symbolic_link", "a symbolic link to ") + p.LinkTarget
	case skillfile.KindFile:
		return cliCopy("entry", "skill_previous_file_prefix", "a file (sha256 ") + p.SHA256 + cliCopy("entry", "skill_previous_file_suffix", "), kept as a backup")
	case skillfile.KindAbsent:
		return cliCopy("entry", "skill_previous_nothing", "nothing")
	}
	return cliCopy("entry", "skill_previous_unknown", "unknown")
}
