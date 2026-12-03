package imagemcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
)

const (
	defaultImageModel   = "gpt-image-2"
	maxInputImageBytes  = 50 << 20
	maxResponseBodySize = 64 << 20
	imageRequestTimeout = 5 * time.Minute
)

var (
	validModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`)
	validSize    = regexp.MustCompile(`^(auto|[1-9][0-9]{1,3}x[1-9][0-9]{1,3})$`)
)

type commonOptions struct {
	Model        string `json:"model"`
	Size         string `json:"size"`
	Quality      string `json:"quality"`
	Background   string `json:"background"`
	OutputFormat string `json:"output_format"`
}

type generateArgs struct {
	Prompt     string `json:"prompt"`
	OutputPath string `json:"output_path"`
	commonOptions
}

type editArgs struct {
	ImagePaths []string `json:"image_paths"`
	MaskPath   string   `json:"mask_path"`
	Prompt     string   `json:"prompt"`
	OutputPath string   `json:"output_path"`
	commonOptions
}

type imageResult struct {
	Path          string
	MIMEType      string
	Data          []byte
	RevisedPrompt string
}

type normalizedOptions struct {
	model        string
	size         string
	quality      string
	background   string
	outputFormat string
	mimeType     string
}

func validateEndpointAndKey(base, key string) (*url.URL, error) {
	u, err := connect.ServerURL(base)
	if err != nil {
		return nil, err
	}
	if key == "" || len(key) > 4096 || strings.IndexFunc(key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return nil, errors.New("生图 API 密钥格式无效，请重新检查设备接入")
	}
	return u, nil
}

func resolveOptions(opts commonOptions, outputPath string) (normalizedOptions, string, error) {
	trimmedOut := strings.TrimSpace(outputPath)
	if trimmedOut == "" || strings.ContainsRune(trimmedOut, 0) {
		return normalizedOptions{}, "", errors.New("请提供有效的图片保存路径 output_path")
	}
	absOut, err := filepath.Abs(trimmedOut)
	if err != nil {
		return normalizedOptions{}, "", errors.New("无法解析图片保存路径")
	}
	if info, err := os.Lstat(absOut); err == nil && !info.Mode().IsRegular() {
		return normalizedOptions{}, "", errors.New("output_path 已存在且不是普通文件")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return normalizedOptions{}, "", fmt.Errorf("无法检查保存路径: %w", err)
	}

	model := strings.TrimSpace(opts.Model)
	if model == "" {
		model = defaultImageModel
	}
	if !validModelID.MatchString(model) {
		return normalizedOptions{}, "", errors.New("生图模型名称格式无效")
	}

	size := strings.TrimSpace(opts.Size)
	if size != "" && !validSize.MatchString(size) {
		return normalizedOptions{}, "", errors.New("不支持的尺寸格式，请使用 auto 或 WIDTHxHEIGHT")
	}

	quality := strings.TrimSpace(opts.Quality)
	switch quality {
	case "", "auto", "low", "medium", "high":
	default:
		return normalizedOptions{}, "", errors.New("quality 仅支持 auto、low、medium 或 high")
	}

	background := strings.TrimSpace(opts.Background)
	switch background {
	case "", "auto", "opaque", "transparent":
	default:
		return normalizedOptions{}, "", errors.New("background 仅支持 auto、opaque 或 transparent")
	}

	format := strings.ToLower(strings.TrimSpace(opts.OutputFormat))
	if format == "" {
		switch strings.ToLower(filepath.Ext(absOut)) {
		case ".jpg", ".jpeg":
			format = "jpeg"
		case ".webp":
			format = "webp"
		default:
			format = "png"
		}
	}
	var mimeType string
	switch format {
	case "png":
		mimeType = "image/png"
	case "jpeg":
		mimeType = "image/jpeg"
	case "webp":
		mimeType = "image/webp"
	default:
		return normalizedOptions{}, "", errors.New("output_format 仅支持 png、jpeg 或 webp")
	}

	return normalizedOptions{
		model:        model,
		size:         size,
		quality:      quality,
		background:   background,
		outputFormat: format,
		mimeType:     mimeType,
	}, absOut, nil
}

func (s Server) generateImage(ctx context.Context, base, key string, args generateArgs) (imageResult, error) {
	u, err := validateEndpointAndKey(base, key)
	if err != nil {
		return imageResult{}, err
	}
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return imageResult{}, errors.New("prompt 不能为空")
	}
	opts, absOut, err := resolveOptions(args.commonOptions, args.OutputPath)
	if err != nil {
		return imageResult{}, err
	}

	payload := map[string]any{
		"model":         opts.model,
		"prompt":        prompt,
		"output_format": opts.outputFormat,
	}
	if opts.size != "" {
		payload["size"] = opts.size
	}
	if opts.quality != "" {
		payload["quality"] = opts.quality
	}
	if opts.background != "" {
		payload["background"] = opts.background
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return imageResult{}, errors.New("无法编码生图请求")
	}

	raw, revised, actualFormat, err := s.doImageRequest(ctx, u.JoinPath("images", "generations"), key, "application/json", bytes.NewReader(body))
	if err != nil {
		return imageResult{}, err
	}
	return persistImage(absOut, raw, revised, actualFormat, opts.mimeType)
}

func (s Server) editImage(ctx context.Context, base, key string, args editArgs) (imageResult, error) {
	u, err := validateEndpointAndKey(base, key)
	if err != nil {
		return imageResult{}, err
	}
	prompt := strings.TrimSpace(args.Prompt)
	if prompt == "" {
		return imageResult{}, errors.New("prompt 不能为空")
	}
	if len(args.ImagePaths) == 0 || len(args.ImagePaths) > 5 {
		return imageResult{}, errors.New("image_paths 须包含 1 到 5 张本地图片路径")
	}
	opts, absOut, err := resolveOptions(args.commonOptions, args.OutputPath)
	if err != nil {
		return imageResult{}, err
	}

	var formBuf bytes.Buffer
	writer := multipart.NewWriter(&formBuf)
	for _, field := range [][2]string{
		{"model", opts.model},
		{"prompt", prompt},
		{"output_format", opts.outputFormat},
		{"size", opts.size},
		{"quality", opts.quality},
		{"background", opts.background},
	} {
		if field[1] == "" {
			continue
		}
		if err := writer.WriteField(field[0], field[1]); err != nil {
			return imageResult{}, errors.New("无法编码改图参数")
		}
	}

	imageField := "image"
	if len(args.ImagePaths) > 1 {
		imageField = "image[]"
	}
	for _, imgPath := range args.ImagePaths {
		if err := attachImagePart(writer, imageField, imgPath, false); err != nil {
			return imageResult{}, err
		}
	}
	if strings.TrimSpace(args.MaskPath) != "" {
		if err := attachImagePart(writer, "mask", args.MaskPath, true); err != nil {
			return imageResult{}, err
		}
	}
	if err := writer.Close(); err != nil {
		return imageResult{}, errors.New("无法完成改图请求体")
	}

	raw, revised, actualFormat, err := s.doImageRequest(ctx, u.JoinPath("images", "edits"), key, writer.FormDataContentType(), &formBuf)
	if err != nil {
		return imageResult{}, err
	}
	return persistImage(absOut, raw, revised, actualFormat, opts.mimeType)
}

func attachImagePart(w *multipart.Writer, field, rawPath string, pngOnly bool) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return errors.New("输入图片路径无效")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return fmt.Errorf("无法读取输入图片 %s: %w", filepath.Base(trimmed), err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxInputImageBytes {
		return fmt.Errorf("输入图片 %s 不是有效的普通文件或超过 50 MiB", filepath.Base(trimmed))
	}
	f, err := os.Open(trimmed)
	if err != nil {
		return fmt.Errorf("无法打开输入图片 %s: %w", filepath.Base(trimmed), err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxInputImageBytes+1))
	if err != nil || int64(len(data)) > maxInputImageBytes || len(data) == 0 {
		return fmt.Errorf("读取输入图片 %s 失败", filepath.Base(trimmed))
	}
	detected := http.DetectContentType(data)
	switch detected {
	case "image/png":
	case "image/jpeg", "image/webp":
		if pngOnly {
			return errors.New("mask_path 必须是 PNG 格式图片")
		}
	default:
		return fmt.Errorf("输入图片 %s 格式不受支持（仅支持 PNG、JPEG、WebP）", filepath.Base(trimmed))
	}

	safeName := strings.NewReplacer(`"`, "_", `\`, "_").Replace(filepath.Base(trimmed))
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, safeName))
	header.Set("Content-Type", detected)
	part, err := w.CreatePart(header)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

func (s Server) doImageRequest(ctx context.Context, destination *url.URL, key, contentType string, body io.Reader) ([]byte, string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, imageRequestTimeout)
	defer cancel()

	client := http.Client{}
	if s.HTTP != nil {
		client = *s.HTTP
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, destination.String(), body)
	if err != nil {
		return nil, "", "", errors.New("无法构建生图请求")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+key)

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", ctx.Err()
		}
		return nil, "", "", errors.New("无法连接模型网关，请检查网络连接、代理设置或 TLS 证书")
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodySize+1))
	if err != nil || len(respBytes) > maxResponseBodySize {
		return nil, "", "", errors.New("读取生图响应失败或响应过大")
	}

	if resp.StatusCode != http.StatusOK {
		return nil, "", "", formatAPIError(resp.StatusCode, respBytes)
	}

	var parsed struct {
		OutputFormat string `json:"output_format"`
		Data         []struct {
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil || len(parsed.Data) == 0 || strings.TrimSpace(parsed.Data[0].B64JSON) == "" {
		return nil, "", "", errors.New("模型网关未返回有效的图片数据")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(parsed.Data[0].B64JSON))
	if err != nil || len(decoded) == 0 {
		return nil, "", "", errors.New("模型网关返回的图片 Base64 无法解码")
	}
	return decoded, parsed.Data[0].RevisedPrompt, strings.ToLower(strings.TrimSpace(parsed.OutputFormat)), nil
}

func formatAPIError(status int, body []byte) error {
	var apiErr struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &apiErr) == nil {
		msg := strings.TrimSpace(apiErr.Error.Message)
		if msg != "" {
			if len(msg) > 500 {
				msg = msg[:500]
			}
			return fmt.Errorf("模型网关拒绝生图请求（HTTP %d）: %s", status, msg)
		}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return fmt.Errorf("模型网关拒绝了当前密钥（HTTP %d）", status)
	}
	return fmt.Errorf("模型网关返回 HTTP %d", status)
}

func persistImage(absOut string, data []byte, revisedPrompt, reportedFormat, fallbackMIME string) (imageResult, error) {
	mimeType := fallbackMIME
	switch reportedFormat {
	case "png":
		mimeType = "image/png"
	case "jpeg", "jpg":
		mimeType = "image/jpeg"
	case "webp":
		mimeType = "image/webp"
	default:
		if detected := http.DetectContentType(data); strings.HasPrefix(detected, "image/") {
			mimeType = detected
		}
	}

	parent := filepath.Dir(absOut)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return imageResult{}, fmt.Errorf("无法创建输出目录: %w", err)
	}
	if info, err := os.Lstat(absOut); err == nil && !info.Mode().IsRegular() {
		return imageResult{}, errors.New("output_path 已存在且不是普通文件")
	}
	tmp, err := os.CreateTemp(parent, ".keydock-image-*")
	if err != nil {
		return imageResult{}, fmt.Errorf("无法写入临时图片文件: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0644); err != nil {
		tmp.Close()
		return imageResult{}, err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return imageResult{}, fmt.Errorf("写入图片数据失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return imageResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return imageResult{}, err
	}
	if err := os.Rename(tmpName, absOut); err != nil {
		return imageResult{}, fmt.Errorf("保存图片文件失败: %w", err)
	}

	return imageResult{
		Path:          absOut,
		MIMEType:      mimeType,
		Data:          data,
		RevisedPrompt: revisedPrompt,
	}, nil
}
