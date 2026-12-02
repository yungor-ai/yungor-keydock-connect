package imagegen

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
)

//go:embed runtime/pyproject.toml
var projectFile []byte

//go:embed runtime/uv.lock
var lockFile []byte

// Run invokes the installed Codex image skill with the active KeyDock profile.
func Run(ctx context.Context, home, stateDir, executable, base, key string, args []string) error {
	if err := validateArguments(args); err != nil {
		return err
	}
	if !filepath.IsAbs(home) || !filepath.IsAbs(stateDir) || !filepath.IsAbs(executable) {
		return errors.New("生图运行目录必须为绝对路径")
	}
	if _, err := connect.ServerURL(base); err != nil {
		return err
	}
	if key == "" || len(key) > 4096 || strings.IndexFunc(key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return errors.New("生图 API 密钥格式无效，请重新检查设备接入")
	}
	script := filepath.Join(home, "skills", ".system", "imagegen", "scripts", "image_gen.py")
	if err := regularFile(script); err != nil {
		return errors.New("找不到 Codex 自带的 imagegen 脚本，请在 Codex 中安装或更新系统技能")
	}
	uv := filepath.Join(filepath.Dir(executable), "..", "Helpers", "uv")
	if runtime.GOOS == "windows" {
		uv = filepath.Join(filepath.Dir(executable), "runtime", "uv.exe")
	}
	if err := regularFile(uv); err != nil {
		return errors.New("找不到安装包中的 uv，请重新安装 KeyDock Connect")
	}

	dir := filepath.Join(stateDir, "imagegen")
	project, err := prepareProject(dir)
	if err != nil {
		return fmt.Errorf("无法准备本机生图依赖目录: %w", err)
	}
	venv := filepath.Join(project, ".venv")
	// uv serializes concurrent installations and checks the frozen environment on
	// every run. An interrupted sync is retried before any Python process starts.
	sync := exec.CommandContext(ctx, uv, "sync", "--project", project, "--frozen", "--no-build", "--no-dev", "--no-install-project", "--managed-python", "--python", "3.12", "--no-config")
	sync.Dir = project
	sync.Env = append(systemEnv(), "HOME="+dir, "USERPROFILE="+dir, "LOCALAPPDATA="+dir, "APPDATA="+dir,
		"UV_PROJECT_ENVIRONMENT="+venv, "UV_CACHE_DIR="+filepath.Join(dir, "cache"), "UV_PYTHON_INSTALL_DIR="+filepath.Join(dir, "python"))
	sync.Stderr = os.Stderr
	if err := sync.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("生图运行环境准备失败，请检查 Python 及 PyPI 下载的网络连接后重试: %w", err)
	}

	python := filepath.Join(venv, "bin", "python")
	if runtime.GOOS == "windows" {
		python = filepath.Join(venv, "Scripts", "python.exe")
	}
	cmd := exec.CommandContext(ctx, python, append([]string{"-I", script}, args...)...)
	cmd.Env = append(systemEnv(), userEnv()...)
	cmd.Env = append(cmd.Env, "OPENAI_BASE_URL="+base, "OPENAI_API_KEY="+key)
	output := &redactedWriter{dst: os.Stdout, secret: []byte(key)}
	diagnostics := &redactedWriter{dst: os.Stderr, secret: []byte(key)}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, output, diagnostics
	err = cmd.Run()
	flushErr := errors.Join(output.flush(), diagnostics.flush())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("Codex 生图命令执行失败: %w", err)
	}
	return flushErr
}

func regularFile(path string) error {
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("预期为文件")
	}
	return err
}

// Only expose the official skill's image operations. Options that could select
// another program, credential or destination API are never delegated.
func validateArguments(args []string) error {
	if len(args) == 0 || (args[0] != "generate" && args[0] != "edit" && args[0] != "generate-batch") {
		return errors.New("请选择生图命令 generate、edit 或 generate-batch")
	}
	for i := 1; i < len(args); i++ {
		option, _, assigned := strings.Cut(args[i], "=")
		switch option {
		case "--help", "-h", "--force", "--dry-run", "--augment", "--no-augment", "--fail-fast":
			if assigned {
				return errors.New("生图开关不接受参数值")
			}
		case "--model", "--prompt", "--prompt-file", "--n", "--size", "--quality", "--background",
			"--output-format", "--output-compression", "--moderation", "--out", "--out-dir", "--use-case",
			"--scene", "--subject", "--style", "--composition", "--lighting", "--palette", "--materials",
			"--text", "--constraints", "--negative", "--downscale-max-dim", "--downscale-suffix",
			"--input", "--concurrency", "--max-attempts", "--image", "--mask", "--input-fidelity":
			if !assigned {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "--") {
					return errors.New("生图选项缺少参数值")
				}
			}
		default:
			return errors.New("不支持此生图选项，请用对应子命令的 --help 查看支持参数")
		}
	}
	return nil
}

func envValues(names ...string) []string {
	var env []string
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func systemEnv() []string {
	env := envValues("LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "TEMP", "TMP")
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		return append(env, "SystemRoot="+root, "PATH="+filepath.Join(root, "System32")+";"+root)
	}
	return append(env, "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
}

func userEnv() []string {
	return envValues("HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA")
}

// Publish both manifests together. The venv must be created at its final path
// because interpreter launchers may contain absolute paths.
func prepareProject(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	hash := sha256.New()
	hash.Write(projectFile)
	hash.Write([]byte{0})
	hash.Write(lockFile)
	project := filepath.Join(dir, fmt.Sprintf("runtime-%x", hash.Sum(nil)[:12]))
	if _, err := os.Stat(project); err == nil {
		return project, verifyManifests(project)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	stage, err := os.MkdirTemp(dir, ".manifest-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	for name, contents := range map[string][]byte{"pyproject.toml": projectFile, "uv.lock": lockFile} {
		if err := os.WriteFile(filepath.Join(stage, name), contents, 0600); err != nil {
			return "", err
		}
	}
	if err := os.Rename(stage, project); err != nil {
		// A concurrent invocation can finish publishing before this rename.
		if checkErr := verifyManifests(project); checkErr != nil {
			return "", errors.Join(err, checkErr)
		}
	}
	return project, nil
}

func verifyManifests(project string) error {
	for name, want := range map[string][]byte{"uv.lock": lockFile, "pyproject.toml": projectFile} {
		got, err := os.ReadFile(filepath.Join(project, name))
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("本机生图依赖文件 %s 与安装包不一致", name)
		}
	}
	return nil
}

// Keep a potential secret prefix between writes. Some API errors echo request
// data in multiple writes or without a trailing newline.
type redactedWriter struct {
	dst             io.Writer
	secret, pending []byte
}

func (w *redactedWriter) Write(b []byte) (int, error) {
	data := append(w.pending, b...)
	w.pending = nil
	for {
		pos := bytes.Index(data, w.secret)
		if pos < 0 {
			break
		}
		if _, err := w.dst.Write(data[:pos]); err != nil {
			return 0, err
		}
		if _, err := io.WriteString(w.dst, "[redacted]"); err != nil {
			return 0, err
		}
		data = data[pos+len(w.secret):]
	}
	retain := min(len(data), len(w.secret)-1)
	for retain > 0 && !bytes.Equal(data[len(data)-retain:], w.secret[:retain]) {
		retain--
	}
	if _, err := w.dst.Write(data[:len(data)-retain]); err != nil {
		return 0, err
	}
	w.pending = append(w.pending, data[len(data)-retain:]...)
	return len(b), nil
}

func (w *redactedWriter) flush() error {
	_, err := w.dst.Write(w.pending)
	w.pending = nil
	return err
}
