package codex

import "path/filepath"

// ImageProfile resolves the gateway and its credential together from the same
// protected revision. A different Codex home or provider must not inherit it.
func ImageProfile(home, stateDir string) (base, key string, err error) {
	return system(stateDir).imageProfile(home, stateDir)
}

func (store storage) imageProfile(home, dir string) (string, string, error) {
	home, err := resolveHome(home)
	if err != nil {
		return "", "", err
	}
	var base, key string
	err = underLock(dir, func() error {
		s, err := store.load(dir, home)
		if err != nil {
			return err
		}
		if s == nil || s.Active == nil || !s.Active.MCP {
			return profileMismatch
		}
		executable, err := store.executable()
		if err != nil || s.Active.Command != executable {
			return profileMismatch
		}
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		if _, err := s.managedSettings(cfg); err != nil {
			return err
		}
		if err := validInputs(s.Active.BaseURL, s.Active.Model, s.Active.Key); err != nil {
			return err
		}
		base, key = s.Active.BaseURL, s.Active.Key
		return nil
	})
	return base, key, err
}
