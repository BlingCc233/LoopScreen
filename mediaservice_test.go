package main

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMediaServiceServesRangeRequests(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "sample-*.mp4")
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte{0x42}, 1024)
	if _, err := file.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	media := NewMediaService()
	if err := media.ServiceStartup(t.Context(), application.ServiceOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := media.ServiceShutdown(); err != nil {
			t.Fatal(err)
		}
	})

	item, err := media.newMediaItem(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(item.URL, "http://127.0.0.1:") {
		t.Fatalf("expected local http media URL, got %q", item.URL)
	}

	req, err := http.NewRequest(http.MethodGet, item.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-31")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 for range request, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("expected Accept-Ranges header, got %q", resp.Header.Get("Accept-Ranges"))
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "video/mp4" {
		t.Fatalf("expected video/mp4 content type, got %q", contentType)
	}
}

func TestHEV1SampleEntryCompatibilityCopy(t *testing.T) {
	source := filepath.Join(t.TempDir(), "hev1.mp4")
	content := minimalHEV1MP4()
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}

	offsets, err := hev1SampleEntryOffsets(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(offsets) != 1 {
		t.Fatalf("expected one hev1 sample entry, got %d", len(offsets))
	}

	media := NewMediaService()
	media.compatCacheDir = t.TempDir()
	compatible := media.compatibleMediaPath(source)
	if compatible == source {
		t.Fatalf("expected compatibility copy, got original path")
	}

	converted, err := os.ReadFile(compatible)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(converted, []byte("hev1")) {
		t.Fatalf("compatibility copy still contains hev1 sample entry")
	}
	if !bytes.Contains(converted, []byte("hvc1")) {
		t.Fatalf("compatibility copy does not contain hvc1 sample entry")
	}

	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, content) {
		t.Fatalf("original media file was modified")
	}
}

func minimalHEV1MP4() []byte {
	return box("moov",
		box("trak",
			box("mdia",
				box("minf",
					box("stbl",
						box("stsd",
							[]byte{0, 0, 0, 0},
							u32(1),
							box("hev1", bytes.Repeat([]byte{0}, 86)),
						),
					),
				),
			),
		),
	)
}

func box(name string, payloads ...[]byte) []byte {
	size := 8
	for _, payload := range payloads {
		size += len(payload)
	}
	out := make([]byte, 8, size)
	binary.BigEndian.PutUint32(out[:4], uint32(size))
	copy(out[4:8], name)
	for _, payload := range payloads {
		out = append(out, payload...)
	}
	return out
}

func u32(value uint32) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, value)
	return out
}
