package imagemcp

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"

	_ "golang.org/x/image/webp"
)

// Bound decoder allocations before inflating compressed pixels.
const maxDecodedPixels = 32 * 1024 * 1024

func validateGatewayImage(data []byte, requested, reported string) error {
	r := bytes.NewReader(data)
	cfg, format, err := image.DecodeConfig(r)
	if err != nil || format != requested {
		return fmt.Errorf("网关返回的图片与请求格式 %s 不符或无法识别", requested)
	}
	reported = strings.ToLower(strings.TrimSpace(reported))
	if reported == "jpg" {
		reported = "jpeg"
	}
	if reported != "" && reported != format {
		return errors.New("网关声明的图片格式与实际内容不符")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxDecodedPixels/cfg.Height {
		return errors.New("网关返回的图片尺寸无效或超过解码限制")
	}
	// A valid header does not guarantee a complete, decodable image.
	r.Reset(data)
	if _, _, err := image.Decode(r); err != nil {
		return errors.New("网关返回的图片损坏或不完整")
	}
	return nil
}
