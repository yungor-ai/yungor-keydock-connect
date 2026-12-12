package codex

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ResetLogin is independent of Restore: an encrypted restore baseline may be
// missing. The existing enrollment, proxy and other Codex homes are unrelated.
func ResetLogin(ctx context.Context, home, stateDir string) error {
	var logout func(context.Context, string) error
	if cli := codexCLI(); cli != "" {
		logout = func(ctx context.Context, home string) error {
			return runLogout(ctx, cli, home)
		}
	}
	return system(stateDir).resetLogin(ctx, home, stateDir, logout)
}

func runLogout(ctx context.Context, cli, home string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "logout")
	// Never inherit the launcher's project as the working directory. Bind
	// logout to the exact home shown in the dialog. Discard all CLI output.
	cmd.Dir = home
	cmd.Env = logoutEnvironment(cmd.Environ(), home)
	configureLogout(cmd)
	return cmd.Run()
}

// A login reset must not inherit a different Codex profile, API keys or
// token endpoint overrides from the program that launched Connect.
func logoutEnvironment(env []string, home string) []string {
	result := []string{"CODEX_HOME=" + home}
	for _, pair := range env {
		key, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(key) {
		case "HOME", "USER", "LOGNAME", "USERPROFILE", "CFFIXED_USER_HOME",
			"PATH", "LANG", "LC_ALL", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "WINDIR",
			"APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)",
			"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			result = append(result, pair)
		}
	}
	return result
}

func authFileInfo(path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("无法安全访问 auth.json，请确认它是当前账号的普通文件")
	}
	return info, nil
}

func (store storage) resetLogin(ctx context.Context, home, dir string, logout func(context.Context, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(home) {
		return errors.New("请将 CODEX_HOME 设为 Codex 配置目录的绝对路径")
	}
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() {
		return errors.New("无法访问 Codex 配置目录，请检查 CODEX_HOME")
	}
	// Joining filenames would collapse ".." even across a symlink. Do not
	// proceed if the resulting path is different from what the user confirmed.
	home = filepath.Clean(home)
	sameHome := func() bool {
		current, err := os.Lstat(home)
		return err == nil && current.IsDir() && os.SameFile(current, info)
	}
	if !sameHome() || filepath.Dir(home) == home {
		return errors.New("请检查 Codex 配置目录是否存在且不是链接或磁盘根目录")
	}
	if user, err := os.UserHomeDir(); err == nil {
		if root, err := os.Stat(user); err == nil && os.SameFile(info, root) {
			return errors.New("不能直接在用户主目录重置登录，请检查 CODEX_HOME")
		}
	}
	return underLock(dir, func() error {
		if !sameHome() {
			return errors.New("Codex 配置目录已变更，请检查后重试")
		}
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		settings, err := parseSettings(cfg.Data)
		if err != nil {
			return errors.New("config.toml 格式损坏，未重置登录。请从「打开 Codex 配置文件夹」检查配置或还原有效备份")
		}
		auth := filepath.Join(home, "auth.json")
		before, err := authFileInfo(auth)
		if err != nil {
			return err
		}
		// Keep file-only resets local. The official logout command can also
		// revoke grants and is only needed to address the OS credential store.
		switch settings["cli_auth_credentials_store"] {
		case nil, "file", "ephemeral":
			logout = nil
		case "auto", "keyring":
			if logout == nil {
				return errors.New("系统凭据需要 Codex CLI，未重置登录。请安装后以普通用户身份重新打开接入助手")
			}
		default:
			return errors.New("无法识别 Codex 登录存储方式，请检查 cli_auth_credentials_store")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := store.detachForReset(home, dir, cfg, settings, logout != nil); err != nil {
			return err
		}
		if !sameHome() || ctx.Err() != nil {
			return errors.New("配置已处理，登录清理已取消。请重试")
		}
		// No auth file contents are ever loaded into Connect or backed up.
		now, err := authFileInfo(auth)
		if err != nil || (before == nil) != (now == nil) || (now != nil &&
			(!os.SameFile(before, now) || before.Size() != now.Size() || !before.ModTime().Equal(now.ModTime()))) {
			return errors.New("配置已处理，但登录文件有变化。请完全退出 Codex 后重试")
		}
		if logout != nil {
			if err := logout(ctx, home); err != nil {
				return errors.New("配置已处理，但 Codex 退出登录未完成。请完全退出 Codex 后重试，或在相同 CODEX_HOME 下执行 codex logout")
			}
		} else if now != nil {
			if err := os.Remove(auth); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return errors.New("配置已处理，但未能删除 auth.json。请检查文件权限后重试")
			}
		}
		if _, err := os.Lstat(auth); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("配置已处理，但无法确认 auth.json 已清除。请完全退出 Codex 后重试")
		}
		return nil
	})
}
