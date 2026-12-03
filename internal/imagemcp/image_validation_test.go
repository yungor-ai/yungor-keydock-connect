package imagemcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestGatewayImageValidation(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 4, 3)), nil); err != nil {
		t.Fatal(err)
	}
	webp := mustDecodeBase64("UklGRjwAAABXRUJQVlA4IDAAAAAQAgCdASoBAAEAAUAmJaACdLoB+AH4AAPIAP7vvVf+5v/g7J/gh/+vRB4g352QAAA=")
	oversized := bytes.Clone(tinyPNG)
	binary.BigEndian.PutUint32(oversized[16:20], maxDecodedPixels+1)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	for _, tc := range []struct {
		name, requested, reported string
		data                      []byte
		valid                     bool
	}{
		{"PNG", "png", "", tinyPNG, true},
		{"JPEG", "jpeg", "JPG", jpg.Bytes(), true},
		{"WebP", "webp", "webp", webp, true},
		{"text reported as PNG", "png", "png", []byte("not an image"), false},
		{"truncated PNG", "png", "png", tinyPNG[:len(tinyPNG)-12], false},
		{"truncated JPEG", "jpeg", "jpeg", jpg.Bytes()[:jpg.Len()-12], false},
		{"truncated WebP", "webp", "webp", webp[:len(webp)/2], false},
		{"wrong requested format", "jpeg", "png", tinyPNG, false},
		{"wrong reported format", "png", "webp", tinyPNG, false},
		{"oversized dimensions", "png", "png", oversized, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateGatewayImage(tc.data, tc.requested, tc.reported); (err == nil) != tc.valid {
				t.Fatalf("valid=%t, error=%v", tc.valid, err)
			}
		})
	}
}

func TestInvalidGatewayResponseDoesNotCreateImage(t *testing.T) {
	data := base64.StdEncoding.EncodeToString([]byte("an ordinary text document"))
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output_format": "png",
			"data":          []map[string]string{{"b64_json": data}},
		})
	}))
	defer gateway.Close()

	dir := t.TempDir()
	ctx := WithWorkspace(context.Background(), dir)
	server := Server{HTTP: gateway.Client()}
	_, err := server.generateImage(ctx, gateway.URL+"/v1", "fixture", generateArgs{
		Prompt: "fixture", OutputPath: "result.png",
	})
	if err == nil {
		t.Fatal("generate_image accepted text as a PNG")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "result.png")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("unexpected output after rejecting the response: %v", statErr)
	}
}
