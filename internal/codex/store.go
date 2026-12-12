package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/yungor-ai/yungor-keydock-connect/internal/atomicfile"
)

var conflict = errors.New("Codex 配置已被其他程序或用户修改，请点击「连接并测试」重新同步（将自动备份当前配置）")
var profileMismatch = errors.New("本机 Codex 配置与当前设备不一致，请点击「连接并测试」同步")
var invalidModel = errors.New("本机 Codex 未配置有效的模型")
var missingBackup = errors.New("找不到原配置备份，Codex 仍在使用 KeyDock。如需重新登录，请选择「更多操作」里的「重置 Codex 登录…」")

type snapshot struct {
	Present bool
	Data    []byte
	Mode    fs.FileMode
}

func (s snapshot) digest() string {
	if !s.Present {
		return "absent"
	}
	hash := sha256.Sum256(s.Data)
	return hex.EncodeToString(hash[:])
}

func readSnapshot(path string) (snapshot, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return snapshot{}, nil
	}
	if err != nil {
		return snapshot{}, err
	}
	if !info.Mode().IsRegular() {
		return snapshot{}, errors.New("配置路径必须是普通文件")
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return snapshot{}, nil
	}
	return snapshot{true, raw, info.Mode().Perm()}, err
}

func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	return atomicfile.Write(path, data, mode)
}

type revision struct {
	Digest                  string
	Key                     string
	BaseURL, Model, Command string
	PreferredModel          bool   `json:"PreferredModel,omitempty"`
	MCP                     bool   `json:"MCP,omitempty"`
	MCPConfigVersion        int    `json:"MCPConfigVersion,omitempty"`
	ImageInstructions       string `json:"ImageInstructions,omitempty"` // Retained only to remove v0.4.13 instructions on upgrade or restore.
}

type pending struct {
	Target   revision
	Restore  bool
	Before   string
	Baseline *snapshot
}

// The restore baseline and device keys in state are encrypted together.
// Pending lets the next process resolve a crash between the two renames.
type state struct {
	Version  int
	Home     string
	Original snapshot
	Active   *revision
	Pending  *pending
}

func (s *state) expected() string {
	if s.Active != nil {
		return s.Active.Digest
	}
	return s.Original.digest()
}

func (s *state) matchesProfile(base, key, executable string) bool {
	return s != nil && s.Active != nil && s.Active.MCP && s.Active.MCPConfigVersion == currentMCPConfigVersion && s.Active.Key == key && s.Active.BaseURL == base && s.Active.Command == executable
}

type storage struct {
	seal, open func([]byte) ([]byte, error)
	executable func() (string, error)
	now        func() time.Time
}

func system(stateDir string) storage {
	return storage{
		seal:       func(data []byte) ([]byte, error) { return ProtectForState(stateDir, data) },
		open:       func(data []byte) ([]byte, error) { return UnprotectForState(stateDir, data) },
		executable: resolvedExecutable,
		now:        time.Now,
	}
}

// resolvedExecutable canonicalizes the launcher path so starting the helper
// through a symlink still matches the recorded command of a configured revision.
func resolvedExecutable() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return canonicalPath(path), nil
}

// canonicalPath resolves symlinked launchers; an unresolvable path (for
// example a deleted file behind a running process) is returned unchanged.
func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

const stateName = "codex-state.bin"
const backupPrefix = "config.toml.keydock-backup-"

func (store storage) writeBackup(home string, cfg snapshot) (string, error) {
	if !cfg.Present {
		return "", nil
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return "", err
	}
	now := time.Now
	if store.now != nil {
		now = store.now
	}
	stamp := now().Format("20060102-150405")
	for i := 0; i < 1000; i++ {
		name := backupPrefix + stamp
		if i > 0 {
			name = fmt.Sprintf("%s%s-%d", backupPrefix, stamp, i)
		}
		path := filepath.Join(home, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("无法备份现有 Codex 配置: %w", err)
		}
		_, writeErr := f.Write(cfg.Data)
		syncErr := f.Sync()
		closeErr := f.Close()
		if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
			_ = os.Remove(path)
			return "", fmt.Errorf("无法备份现有 Codex 配置: %w", err)
		}
		return path, nil
	}
	return "", errors.New("无法生成唯一的 Codex 配置备份文件名")
}

func (store storage) save(dir string, s *state) error {
	path := filepath.Join(dir, stateName)
	if s == nil {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	protected, err := store.seal(raw)
	if err != nil {
		return err
	}
	return writeAtomic(path, protected, 0600)
}

func (store storage) load(dir, home string) (*state, error) {
	s, _, err := store.loadState(dir, home, false)
	return s, err
}

func (store storage) loadState(dir, home string, allowConflict bool) (*state, bool, error) {
	f, err := readSnapshot(filepath.Join(dir, stateName))
	if err != nil || !f.Present {
		return nil, false, err
	}
	raw, err := store.open(f.Data)
	if err != nil {
		return nil, false, fmt.Errorf("无法解密 Codex 状态: %w", err)
	}
	var s state
	if err = json.Unmarshal(raw, &s); err != nil || s.Version != 1 || !filepath.IsAbs(s.Home) {
		return nil, false, errors.New("Codex 备份格式无效")
	}
	if home != "" && s.Home != home {
		return nil, false, errors.New("此备份属于另一个 Codex 配置目录")
	}
	if s.Pending == nil {
		return &s, false, nil
	}
	cfg, err := readSnapshot(filepath.Join(s.Home, "config.toml"))
	if err != nil {
		return nil, false, err
	}
	switch cfg.digest() {
	case s.Pending.Target.Digest:
		if s.Pending.Restore {
			return nil, false, store.save(dir, nil)
		}
		s.Active = &s.Pending.Target
		if s.Pending.Baseline != nil {
			s.Original = *s.Pending.Baseline
		}
	case s.Pending.Before:
		if s.Active == nil {
			return nil, false, store.save(dir, nil)
		}
	default:
		if !allowConflict {
			return nil, false, conflict
		}
		s.Pending = nil
		return &s, true, nil
	}
	s.Pending = nil
	return &s, false, store.save(dir, &s)
}

func underLock(dir string, do func() error) error {
	if dir == "" {
		return errors.New("缺少应用状态目录")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "codex.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close() // Closing the handle releases the OS lock, even on process exit.
	if err := lock(f); err != nil {
		return err
	}
	return do()
}

func resolveHome(home string) (string, error) {
	if home == "" {
		return "", errors.New("缺少 Codex 配置目录")
	}
	return filepath.Abs(home)
}

func Apply(home, stateDir, baseURL, model, key string) error {
	return system(stateDir).apply(home, stateDir, baseURL, model, key)
}

func (store storage) apply(home, dir, base, model, key string) error {
	return store.writeModel(home, dir, base, model, key, false)
}

// SetModel changes only the local model of the matching, currently configured KeyDock profile.
func SetModel(home, stateDir, baseURL, model, key string) error {
	return system(stateDir).setModel(home, stateDir, baseURL, model, key)
}

func (store storage) setModel(home, dir, base, model, key string) error {
	return store.writeModel(home, dir, base, model, key, true)
}

func (store storage) writeModel(home, dir, base, model, key string, explicit bool) error {
	if err := validInputs(base, model, key); err != nil {
		return err
	}
	home, err := resolveHome(home)
	if err != nil {
		return err
	}
	exe, err := store.executable()
	if err != nil {
		return err
	}
	return underLock(dir, func() error {
		s, pendingConflict, err := store.loadState(dir, home, true)
		if err != nil {
			return err
		}
		if explicit && !s.matchesProfile(base, key, exe) {
			return profileMismatch
		}
		rev := revision{MCPConfigVersion: currentMCPConfigVersion, BaseURL: base, Model: model, Key: key, Command: exe, PreferredModel: explicit}
		err = store.applyModel(home, dir, s, rev, pendingConflict, rebaseConfig)
		if err != configChanged {
			return err
		}
		// Rebase once to keep the editor's changes in the live file as well
		// as in history. If it keeps writing, back up the latest file and
		// finish the same save without requiring another click.
		return store.applyModel(home, dir, s, rev, pendingConflict, overwriteConfig)
	})
}

type configWritePolicy int

const (
	guardConfig configWritePolicy = iota
	rebaseConfig
	overwriteConfig
)

var configChanged = errors.New("Codex configuration changed during preparation")

func (store storage) applyModel(home, dir string, s *state, rev revision, pendingConflict bool, policy configWritePolicy) error {
	cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
	if err != nil {
		return err
	}
	if s == nil {
		s = &state{Version: 1, Home: home, Original: cfg}
	}
	baseline, data, err := rev.renderForConfig(s, cfg, pendingConflict)
	if err != nil {
		return err
	}
	next := snapshot{Present: true, Data: data}
	rev.Digest = next.digest()
	return store.transition(dir, s, pending{Target: rev, Before: cfg.digest(), Baseline: &baseline}, next, policy)
}

func (rev *revision) renderForConfig(s *state, cfg snapshot, pendingConflict bool) (snapshot, []byte, error) {
	if pendingConflict {
		return rev.recover(s, cfg)
	}
	baseline, err := s.unconfigured(cfg)
	if err != nil {
		return rev.recover(s, cfg)
	}
	var previousRegistration map[string]any
	if !rev.PreferredModel && s.Active != nil && strings.TrimRight(s.Active.BaseURL, "/") == strings.TrimRight(rev.BaseURL, "/") {
		live, err := parseSettings(cfg.Data)
		if err != nil {
			return rev.recover(s, cfg)
		}
		liveModel, _ := live["model"].(string)
		if validValue(liveModel) && (liveModel != s.Active.Model || s.Active.PreferredModel) {
			rev.Model, rev.PreferredModel = liveModel, true
		}
		// Options such as approvals and headers belong to this registration.
		if s.Active.Command == rev.Command {
			previousRegistration = live
		}
	}
	// A reconnect to the same registration can preserve the full TOML text,
	// including user comments, inline tables and per-tool options.
	sameRegistration := s.Active != nil && s.Active.MCP && s.Active.MCPConfigVersion == currentMCPConfigVersion && s.Active.BaseURL == rev.BaseURL && s.Active.Command == rev.Command
	var data []byte
	if sameRegistration {
		rev.MCP = s.Active.MCP
		rev.ImageInstructions = s.Active.ImageInstructions
		data, err = renderModel(cfg.Data, rev.Model)
	} else {
		data, err = rev.render(baseline.Data, previousRegistration)
	}
	if err != nil {
		return rev.recover(s, cfg)
	}
	return baseline, data, nil
}

func (store storage) cancelTransition(dir string, s *state, reason error) error {
	s.Pending = nil
	if s.Active == nil {
		s = nil
	}
	if err := store.save(dir, s); err != nil {
		return errors.Join(reason, err)
	}
	return reason
}

func (store storage) backupBeforeReplace(path string, operation pending, policy configWritePolicy) error {
	current, err := readSnapshot(path)
	if err != nil {
		return err
	}
	before := current.digest()
	if policy == rebaseConfig && before != operation.Before {
		return configChanged
	}
	if before == operation.Target.Digest {
		return nil
	}
	home := filepath.Dir(path)
	if _, err := store.writeBackup(home, current); err != nil {
		return err
	}
	// The backup itself can take long enough for another editor to save.
	latest, err := readSnapshot(path)
	if err != nil {
		return err
	}
	if latest.digest() == before {
		return nil
	}
	if policy == rebaseConfig {
		return configChanged
	}
	if latest.digest() != operation.Target.Digest {
		_, err = store.writeBackup(home, latest)
	}
	return err
}

func (store storage) transition(dir string, s *state, operation pending, next snapshot, policy configWritePolicy) error {
	s.Pending = &operation
	if err := store.save(dir, s); err != nil {
		return err
	}
	path := filepath.Join(s.Home, "config.toml")
	cur, err := readSnapshot(path)
	if err != nil {
		return store.cancelTransition(dir, s, err)
	}
	if cur.digest() != operation.Before {
		switch policy {
		case rebaseConfig:
			return store.cancelTransition(dir, s, configChanged)
		case guardConfig:
			return store.cancelTransition(dir, s, conflict)
		}
	}
	if policy != guardConfig {
		next.Mode = 0600
		if cur.Present {
			next.Mode = cur.Mode
		}
	}
	if next.Present && (cur.digest() != operation.Target.Digest || cur.Mode != next.Mode) {
		var beforeReplace func() error
		var backupErr error
		if policy != guardConfig {
			beforeReplace = func() error {
				backupErr = store.backupBeforeReplace(path, operation, policy)
				return backupErr
			}
		}
		err = atomicfile.WriteBeforeReplace(path, next.Data, next.Mode, beforeReplace)
		if backupErr != nil {
			return store.cancelTransition(dir, s, backupErr)
		}
	} else if !next.Present && cur.Present {
		err = os.Remove(path)
	}
	if err != nil {
		if live, readErr := readSnapshot(path); readErr == nil && live.digest() != operation.Target.Digest {
			return store.cancelTransition(dir, s, err)
		}
		return err
	} // Prepared record remains recoverable on retry.
	if operation.Restore {
		return store.save(dir, nil)
	}
	s.Active = &operation.Target
	if operation.Baseline != nil {
		s.Original = *operation.Baseline
	}
	s.Pending = nil
	return store.save(dir, s)
}

func Restore(home, stateDir string) error { return system(stateDir).restore(home, stateDir) }
func (store storage) restore(home, dir string) error {
	home, err := resolveHome(home)
	if err != nil {
		return err
	}
	return underLock(dir, func() error {
		s, err := store.load(dir, home)
		if err != nil {
			return err
		}
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		if s == nil {
			if selectsKeyDock(cfg) {
				return missingBackup
			}
			return nil
		}
		baseline, err := s.unconfigured(cfg)
		if err != nil {
			return err
		}
		return store.transition(dir, s, pending{Target: revision{Digest: baseline.digest()}, Restore: true, Before: cfg.digest()}, baseline, guardConfig)
	})
}

func Credential(stateDir string) (string, error) { return system(stateDir).credential(stateDir) }
func (store storage) credential(dir string) (string, error) {
	var key string
	err := underLock(dir, func() error {
		s, err := store.load(dir, "")
		if err != nil {
			return err
		}
		if s == nil || s.Active == nil {
			return errors.New("尚未配置 KeyDock 凭据")
		}
		key = s.Active.Key
		return nil
	})
	return key, err
}

func selectsKeyDock(cfg snapshot) bool {
	live, err := parseSettings(cfg.Data)
	return err == nil && live["model_provider"] == providerID
}

func Configured(home, stateDir string) bool { return system(stateDir).configured(home, stateDir) }
func (store storage) configured(home, dir string) bool {
	home, err := resolveHome(home)
	if err != nil {
		return false
	}
	// Keep the restore action available if KeyDock is selected but its backup
	// is missing. Checking on a fresh install must not create any files.
	if _, err := os.Stat(filepath.Join(dir, stateName)); errors.Is(err, fs.ErrNotExist) {
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		return err == nil && selectsKeyDock(cfg)
	} else if err != nil {
		return false
	}
	var selected bool
	err = underLock(dir, func() error {
		s, err := store.load(dir, home)
		if err != nil || s == nil || s.Active == nil {
			return err
		}
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		var values struct {
			Provider string `toml:"model_provider"`
		}
		if err := toml.Unmarshal(bytes.TrimPrefix(cfg.Data, []byte{0xef, 0xbb, 0xbf}), &values); err != nil {
			return err
		}
		selected = values.Provider == providerID
		return nil
	})
	return err == nil && selected
}

// Matches reports whether the live configuration can use the given profile and model.
func Matches(home, stateDir, baseURL, model, key string) bool {
	return system(stateDir).matches(home, stateDir, baseURL, model, key)
}

func (store storage) matches(home, dir, base, model, key string) bool {
	live, err := store.matchingModel(home, dir, base, key)
	return err == nil && live == model
}

// MatchingModel returns the live model when the KeyDock provider and credential helper match the profile.
func MatchingModel(home, stateDir, baseURL, key string) (string, error) {
	return system(stateDir).matchingModel(home, stateDir, baseURL, key)
}

func (store storage) matchingModel(home, dir, base, key string) (string, error) {
	home, err := resolveHome(home)
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", profileMismatch
	}
	// A status check on a fresh install must not create state files.
	if _, err := os.Stat(filepath.Join(dir, stateName)); err != nil {
		return "", profileMismatch
	}
	executable, err := store.executable()
	if err != nil {
		return "", err
	}
	var model string
	err = underLock(dir, func() error {
		s, err := store.load(dir, home)
		if err != nil {
			return err
		}
		if !s.matchesProfile(base, key, executable) {
			return profileMismatch
		}
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		live, err := s.managedSettings(cfg)
		if err != nil {
			return err
		}
		value, _ := live["model"].(string)
		if !validValue(value) {
			return invalidModel
		}
		model = value
		return nil
	})
	return model, err
}

// State reads the live model and the provider selection in one locked pass, so
// a status query decrypts the credential state and parses config.toml once.
// The returned selection is independent of the model lookup result, matching
// the standalone Configured check.
func State(home, stateDir, baseURL, key string) (model string, configured bool, err error) {
	return system(stateDir).state(home, stateDir, baseURL, key)
}

func (store storage) state(home, dir, base, key string) (string, bool, error) {
	home, err := resolveHome(home)
	if err != nil {
		return "", false, err
	}
	// KeyDock may still be selected after losing the backup. Read the live
	// provider so the restore action can report that without creating state.
	if _, err := os.Stat(filepath.Join(dir, stateName)); errors.Is(err, fs.ErrNotExist) {
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		return "", err == nil && selectsKeyDock(cfg), profileMismatch
	} else if err != nil {
		return "", false, profileMismatch
	}
	var model string
	var selected bool
	err = underLock(dir, func() error {
		s, err := store.load(dir, home)
		if err != nil {
			return err
		}
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		var values struct {
			Provider string `toml:"model_provider"`
		}
		if err := toml.Unmarshal(bytes.TrimPrefix(cfg.Data, []byte{0xef, 0xbb, 0xbf}), &values); err != nil {
			return err
		}
		selected = values.Provider == providerID
		if key == "" {
			return profileMismatch
		}
		executable, err := store.executable()
		if err != nil {
			return err
		}
		if !s.matchesProfile(base, key, executable) {
			return profileMismatch
		}
		live, err := s.managedSettings(cfg)
		if err != nil {
			return err
		}
		value, _ := live["model"].(string)
		if !validValue(value) {
			return invalidModel
		}
		model = value
		return nil
	})
	if err != nil {
		// The provider selection stays meaningful when only the model lookup
		// failed (profile or model value errors), matching Configured alone.
		return "", selected, err
	}
	return model, selected, nil
}
