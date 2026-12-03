package imagemcp

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var errWorkspacePath = errors.New("图片路径必须位于已授权的图片目录内")
var errOutputExists = errors.New("output_path 已存在，请选择新的文件名")

// SetupWorkspace selects the private image directory or an existing directory
// explicitly supplied by the host. Never use the MCP process's working directory.
func SetupWorkspace(defaultPath, explicitPath string, protectedPaths ...string) (string, error) {
	path := explicitPath
	if path == "" {
		path = defaultPath
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("图片目录必须是绝对路径")
	}
	path = filepath.Clean(path)
	if explicitPath == "" {
		if err := os.MkdirAll(path, 0700); err != nil {
			return "", fmt.Errorf("无法创建图片目录: %w", err)
		}
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return "", errors.New("默认图片目录必须是独立的本机目录")
		}
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("无法打开图片目录: %w", err)
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return "", errors.New("图片目录必须是已存在的目录")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("无法确定本机用户目录")
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", fmt.Errorf("无法确定本机用户目录: %w", err)
	}
	if filepath.Dir(canonical) == canonical || pathContains(canonical, home) {
		return "", errors.New("请为图片选择独立目录，不允许磁盘根目录、用户目录或其上级目录")
	}
	for _, protected := range protectedPaths {
		if protected == "" {
			continue
		}
		protected, err := filepath.Abs(protected)
		if err != nil {
			return "", err
		}
		if resolved, err := filepath.EvalSymlinks(protected); err == nil {
			protected = resolved
		}
		if pathContains(canonical, protected) || pathContains(protected, canonical) {
			return "", errors.New("图片目录必须与配置和凭据目录分开")
		}
	}
	return canonical, nil
}

func pathContains(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	if err == nil && filepath.IsLocal(rel) {
		return true
	}
	// A valid alternative spelling may differ in case or another filesystem
	// alias even when filepath.Rel regards it as a different path.
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return false
	}
	for {
		if info, err := os.Stat(path); err == nil && os.SameFile(parentInfo, info) {
			return true
		}
		next := filepath.Dir(path)
		if next == path {
			return false
		}
		path = next
	}
}

type workspaceKey struct{}

type workspaceLocation struct {
	path string
	info os.FileInfo
}

// WithWorkspace binds a trusted directory selected before serving tool calls.
// Tool arguments never control this directory.
func WithWorkspace(ctx context.Context, path string) context.Context {
	if !filepath.IsAbs(path) {
		return ctx
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return ctx
	}
	return context.WithValue(ctx, workspaceKey{}, workspaceLocation{path, info})
}

type imageWorkspace struct {
	path string
	root *os.Root
}

func openWorkspace(ctx context.Context) (*imageWorkspace, error) {
	location, ok := ctx.Value(workspaceKey{}).(workspaceLocation)
	if !ok {
		return nil, errors.New("未配置已授权的 KeyDock 图片目录")
	}
	root, err := os.OpenRoot(location.path)
	if err != nil {
		return nil, fmt.Errorf("无法打开已授权的图片目录: %w", err)
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(location.info, info) {
		root.Close()
		return nil, errors.New("已授权的图片目录发生变化，请重新打开 Codex")
	}
	return &imageWorkspace{path: location.path, root: root}, nil
}

func (w *imageWorkspace) relative(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" || strings.ContainsRune(path, 0) {
		return "", errWorkspacePath
	}
	if filepath.IsAbs(path) {
		var err error
		path, err = filepath.Rel(w.path, path)
		if err != nil {
			return "", errWorkspacePath
		}
	}
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return "", errWorkspacePath
	}
	return filepath.Clean(path), nil
}

func (w *imageWorkspace) outputPath(path string) (string, error) {
	rel, err := w.relative(path)
	if err != nil {
		return "", err
	}
	if _, err := w.root.Lstat(rel); err == nil {
		return "", errOutputExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("无法检查图片保存路径: %w", err)
	}
	return rel, nil
}

func (w *imageWorkspace) openInput(path string) (*os.File, error) {
	rel, err := w.relative(path)
	if err != nil {
		return nil, err
	}
	info, err := w.root.Stat(rel)
	if err != nil {
		return nil, fmt.Errorf("无法读取输入图片 %s: %w", filepath.Base(rel), err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxInputImageBytes {
		return nil, fmt.Errorf("输入图片 %s 不是有效的普通文件或超过 50 MiB", filepath.Base(rel))
	}
	f, err := w.root.Open(rel)
	if err != nil {
		return nil, fmt.Errorf("无法打开输入图片 %s: %w", filepath.Base(rel), err)
	}
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, fmt.Errorf("输入图片 %s 在读取时发生变化", filepath.Base(rel))
	}
	return f, nil
}

func (w *imageWorkspace) saveImage(ctx context.Context, path string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	parent := filepath.Dir(path)
	if err := w.root.MkdirAll(parent, 0700); err != nil {
		return fmt.Errorf("无法创建输出目录: %w", err)
	}
	dir, err := w.root.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("无法打开输出目录: %w", err)
	}
	defer dir.Close()
	stage := ".keydock-image-" + rand.Text()
	f, err := dir.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("无法写入临时图片文件: %w", err)
	}
	defer dir.Remove(stage)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("写入图片数据失败: %w", err)
	}
	// A hard-link publishes the complete file only if the final name is still
	// free. Renaming the staging file could replace a concurrently created file.
	if err := commitImage(ctx, func() error {
		original, err := w.root.Stat(".")
		if err != nil {
			return err
		}
		current, err := os.Lstat(w.path)
		if err != nil || !os.SameFile(original, current) {
			return errors.New("已授权的图片目录发生变化，请重新打开 Codex")
		}
		return w.root.Link(filepath.Join(parent, stage), path)
	}); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errOutputExists
		}
		return fmt.Errorf("保存图片文件失败: %w", err)
	}
	return nil
}
