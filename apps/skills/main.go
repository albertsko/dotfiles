package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"charm.land/huh/v2"
)

type remote struct {
	url  string
	dirs []string // skill folders inside the repo, "skills" when empty
}

var remotes = map[string]remote{
	"cloudflare":   {url: "https://github.com/cloudflare/oxlint-config"},
	"cursor":       {url: "https://github.com/cursor/plugins", dirs: []string{"cursor-team-kit/skills", "pstack/skills"}},
	"emilkowalski": {url: "https://github.com/emilkowalski/skills"},
	"impeccable":   {url: "https://github.com/pbakaus/impeccable", dirs: []string{"plugin/skills"}},
	"jakubkrehel":  {url: "https://github.com/jakubkrehel/skills"},
	"mattpocock":   {url: "https://github.com/mattpocock/skills"},
}

func (r remote) skillDirs() []string {
	if len(r.dirs) == 0 {
		return []string{"skills"}
	}
	return r.dirs
}

var targetPaths = []string{".agents/skills", ".claude/skills", ".codex/skills"}

type skill struct {
	linkName  string
	sourceDir string
	label     string
}

type app struct {
	repoRoot    string
	cacheDir    string
	privateRoot string
	targets     []string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run() error {
	a, err := newApp()
	if err != nil {
		return err
	}
	return a.run()
}

func newApp() (*app, error) {
	repoRoot := os.Getenv("DOTFILES_HOME")
	if repoRoot == "" {
		return nil, errors.New("DOTFILES_HOME is not set")
	}
	repoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return nil, err
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	homeDir, err = filepath.Abs(homeDir)
	if err != nil {
		return nil, err
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(homeDir, ".local", "share")
	}
	cacheDir, err := filepath.Abs(filepath.Join(dataHome, "albertsko-skills"))
	if err != nil {
		return nil, err
	}
	targets := make([]string, 0, len(targetPaths))
	for _, path := range targetPaths {
		targets = append(targets, filepath.Join(homeDir, path))
	}
	return &app{repoRoot: repoRoot, cacheDir: cacheDir, privateRoot: filepath.Join(homeDir, ".local", "state", "dotfiles-private", "skills"), targets: targets}, nil
}

func (a *app) run() error {
	if err := a.syncRepositories(); err != nil {
		return err
	}
	links, err := readLinks(a.targets[0])
	if err != nil {
		return err
	}
	skills, err := a.loadSkills()
	if err != nil {
		return err
	}
	selected, err := chooseSkills(skills, links, filepath.Join(a.repoRoot, "skills"), a.privateRoot)
	if errors.Is(err, huh.ErrUserAborted) {
		fmt.Fprintln(os.Stderr, "Skill links unchanged.")
		return nil
	}
	if err != nil {
		return err
	}
	if err := a.replaceLinks(selected); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Enabled %d skill(s) across %d directories.\n", len(selected), len(a.targets))
	return nil
}

func (a *app) syncRepositories() error {
	for name, r := range remotes {
		if err := syncRepository(r.url, filepath.Join(a.cacheDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func syncRepository(url, dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	_, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return runGit("clone", "--depth", "1", url, dir)
	}
	if err != nil {
		return err
	}
	if err := runGit("-C", dir, "fetch", "--depth", "1", "origin"); err != nil {
		return err
	}
	return runGit("-C", dir, "reset", "--hard", "FETCH_HEAD")
}

func runGit(args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (a *app) loadSkills() ([]skill, error) {
	skills, err := findSkills(filepath.Join(a.repoRoot, "skills"), "local")
	if err != nil {
		return nil, err
	}
	private, err := findSkills(a.privateRoot, "local")
	if err != nil {
		return nil, err
	}
	skills = append(skills, private...)
	for _, name := range slices.Sorted(maps.Keys(remotes)) {
		repo := filepath.Join(a.cacheDir, name)
		for _, dir := range remotes[name].skillDirs() {
			if err := requireSkillDir(repo, dir); err != nil {
				return nil, err
			}
			found, err := findSkills(filepath.Join(repo, dir), name)
			if err != nil {
				return nil, err
			}
			skills = append(skills, found...)
		}
	}
	owners := make(map[string]string)
	for _, skill := range skills {
		if owner, exists := owners[skill.linkName]; exists {
			return nil, fmt.Errorf("duplicate skill %q in %s and %s", skill.linkName, owner, skill.sourceDir)
		}
		owners[skill.linkName] = skill.sourceDir
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].label < skills[j].label })
	return skills, nil
}

// requireSkillDir fails when a cloned remote lacks a listed folder, so an upstream rename is not silent.
func requireSkillDir(repo, dir string) error {
	if _, err := os.Stat(repo); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	_, err := os.Stat(filepath.Join(repo, dir))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remote %s: missing skill folder %s", filepath.Base(repo), dir)
	}
	return err
}

func findSkills(root, source string) ([]skill, error) {
	var skills []skill
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if path == root && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if path != root && strings.HasPrefix(entry.Name(), ".") {
			return fs.SkipDir
		}
		info, err := os.Lstat(filepath.Join(path, "SKILL.md"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		name := filepath.Base(path)
		skills = append(skills, skill{
			linkName:  source + "-" + name,
			sourceDir: path,
			label:     source + ":" + name,
		})
		return fs.SkipDir
	})
	return skills, err
}

func selectedSkills(skills []skill, links map[string]string, localRoot, privateRoot string) map[string]bool {
	enabled := make(map[string]bool, len(links))
	available := make(map[string]bool, len(skills))
	for _, target := range links {
		enabled[target] = true
	}
	for _, skill := range skills {
		available[skill.sourceDir] = true
	}
	for _, skill := range skills {
		if privateRoot == "" || !withinRoot(privateRoot, skill.sourceDir) {
			continue
		}
		relative, err := filepath.Rel(privateRoot, skill.sourceDir)
		oldTarget := filepath.Join(localRoot, relative)
		if err == nil && !available[oldTarget] && links["local-"+filepath.Base(skill.sourceDir)] == oldTarget {
			enabled[skill.sourceDir] = true
		}
	}
	return enabled
}

func chooseSkills(skills []skill, links map[string]string, localRoot, privateRoot string) ([]skill, error) {
	enabled := selectedSkills(skills, links, localRoot, privateRoot)
	options := make([]huh.Option[skill], 0, len(skills))
	for _, skill := range skills {
		options = append(options, huh.NewOption(skill.label, skill).Selected(enabled[skill.sourceDir]))
	}

	var selected []skill
	field := huh.NewMultiSelect[skill]().
		Title("Select skills to enable").
		Options(options...).
		Value(&selected)
	err := huh.NewForm(huh.NewGroup(field)).Run()
	return selected, err
}

func (a *app) replaceLinks(selected []skill) error {
	for _, dir := range a.targets {
		if err := a.removeManagedLinks(dir); err != nil {
			return err
		}
	}
	for _, dir := range a.targets {
		if err := createSkillLinks(dir, selected); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) removeManagedLinks(dir string) error {
	links, err := readLinks(dir)
	if err != nil {
		return err
	}
	privateAvailable := false
	if a.privateRoot != "" {
		_, err := os.Stat(a.privateRoot)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		privateAvailable = err == nil
	}
	for name, target := range links {
		if !withinRoot(filepath.Join(a.repoRoot, "skills"), target) && !withinRoot(a.cacheDir, target) && !(privateAvailable && withinRoot(a.privateRoot, target)) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func withinRoot(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(relative)
}

func createSkillLinks(dir string, selected []skill) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, skill := range selected {
		target, err := filepath.Rel(dir, skill.sourceDir)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, filepath.Join(dir, skill.linkName)); err != nil {
			return err
		}
	}
	return nil
}

func readLinks(dir string) (map[string]string, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a real directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	links := make(map[string]string)
	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := resolveLink(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		links[entry.Name()] = target
	}
	return links, nil
}

func resolveLink(link string) (string, error) {
	target, err := os.Readlink(link)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(target) {
		return filepath.Clean(target), nil
	}
	return filepath.Clean(filepath.Join(filepath.Dir(link), target)), nil
}
