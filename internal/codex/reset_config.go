package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/yungor-ai/yungor-keydock-connect/internal/atomicfile"
)

// detachForReset runs under codex.lock, before clearing the Codex login.
// Unlike Restore, it must work without a usable baseline and must never select
// a previous provider. A retry after a partial reset is safe.
func (store storage) detachForReset(home, dir string, cfg snapshot, live map[string]any, useCLI bool) error {
	// loadState can commit pending writes. Inspect the record without changing
	// it, and only discard helper credentials proven to belong to this home.
	statePath := filepath.Join(dir, stateName)
	record, err := readSnapshot(statePath)
	if err != nil {
		return err
	}
	var owner *state
	if record.Present {
		var s state
		if raw, err := store.open(record.Data); err == nil && json.Unmarshal(raw, &s) == nil &&
			s.Version == 1 && s.Home == home {
			owner = &s
		}
	}

	clean, err := store.resetConfigBytes(cfg, live, owner)
	if err != nil {
		return err
	}
	path := filepath.Join(home, "config.toml")
	checkConfig := func() error { return verifyResetFile(path, cfg) }
	changed := !bytes.Equal(clean, cfg.Data)
	// Codex logout can update provider settings as well. Preserve the live
	// config before handing control to the CLI, even without a KeyDock block.
	if changed || useCLI {
		if err := checkConfig(); err != nil {
			return err
		}
		if _, err := store.writeBackup(home, cfg); err != nil {
			return err
		}
	}
	if changed {
		if err := atomicfile.WriteBeforeReplace(path, clean, cfg.Mode, checkConfig); err != nil {
			return err
		}
		cfg.Data = clean
	}
	if err := checkConfig(); err != nil {
		return err
	}
	if owner != nil {
		if err := verifyResetFile(statePath, record); err != nil {
			return err
		}
		return store.save(dir, nil)
	}
	return nil
}

func verifyResetFile(path string, expected snapshot) error {
	current, err := readSnapshot(path)
	if err != nil {
		return err
	}
	if current.Present != expected.Present || current.Mode != expected.Mode || !bytes.Equal(current.Data, expected.Data) {
		return errors.New("重置期间 Codex 配置发生变化，请完全退出 Codex 并关闭配置编辑器后重试")
	}
	return nil
}

func (store storage) ownsResetProvider(provider map[string]any, owner *state) bool {
	auth, _ := provider["auth"].(map[string]any)
	cmd, _ := auth["command"].(string)
	if cmd == "" || !sameTOMLValue(auth["args"], []any{"--credential"}) {
		return false
	}
	if owner != nil && owner.Active != nil && owner.Active.Command == cmd {
		return true
	}
	if exe, err := store.executable(); err == nil && exe == cmd {
		return true
	}
	// An older installation may have moved, leaving no encrypted baseline.
	return provider["name"] == "KeyDock" && provider["wire_api"] == "responses"
}

// A custom server can have the same name. Require the MCP invocation plus
// a known executable or the matching credential helper in a relocated install.
func (store storage) ownsResetMCP(live map[string]any, owner *state) bool {
	server := mcpValues(live)
	cmd, _ := server["command"].(string)
	if cmd == "" || !sameTOMLValue(server["args"], []any{"--mcp"}) {
		return false
	}
	if owner != nil && owner.Active != nil && owner.Active.MCP && owner.Active.Command == cmd {
		return true
	}
	auth, _ := providerValues(live)["auth"].(map[string]any)
	if auth["command"] == cmd && sameTOMLValue(auth["args"], []any{"--credential"}) {
		return true
	}
	exe, err := store.executable()
	return err == nil && exe == cmd
}

func (store storage) resetConfigBytes(cfg snapshot, live map[string]any, owner *state) ([]byte, error) {
	removeMCP := store.ownsResetMCP(live, owner)
	providers, _ := live["model_providers"].(map[string]any)
	_, registered := providers[providerID]
	if registered && !store.ownsResetProvider(providerValues(live), owner) {
		// Do not remove a custom provider just because it shares our name.
		if live["model_provider"] == providerID || removeMCP {
			return nil, errors.New("无法确认 keydock-connect 提供商属于接入助手，请检查 config.toml 后再重置")
		}
		return cfg.Data, nil
	}
	if live["model_provider"] != providerID && !registered && !removeMCP {
		return cfg.Data, nil
	}

	// The reconnect sanitizer can also repair invalid fields. During a reset
	// allow only removal of the active KeyDock selection and its registrations.
	clean, ok := sanitizeKeyDockFields(cfg, nil, removeMCP)
	unsafe := errors.New("无法单独移除 KeyDock 接入设置，请先检查 Codex 的 config.toml，再重置登录")
	if !ok {
		return nil, unsafe
	}
	result, err := parseSettings(clean.Data)
	if err != nil {
		return nil, unsafe
	}
	if live["model_provider"] == providerID {
		delete(live, "model_provider")
		delete(live, "model")
	}
	removeRegistration := func(key string) {
		table, _ := live[key].(map[string]any)
		delete(table, providerID)
		// A removed table can leave its explicit (empty) parent in TOML.
		if len(table) == 0 && result[key] == nil {
			delete(live, key)
		}
	}
	if registered {
		removeRegistration("model_providers")
	}
	if removeMCP {
		removeRegistration("mcp_servers")
	}
	if !sameTOMLValue(live, result) {
		return nil, unsafe
	}
	return clean.Data, nil
}
