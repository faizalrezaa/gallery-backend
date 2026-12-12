package media

import (
	"bytes"
	"encoding/binary"
	"github.com/NeoRecasata/film-gallery/backend/internal/config"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"
)

func createTestJPEG(width, height int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: 100, G: 150, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80})
	return buf.Bytes()
}

func process(data []byte, name string) (*Processed, error) {
	p := NewProcessor(&config.Config{UploadMaxFileMB: 20, ImageMaxWidth: 8000, ImageMaxHeight: 8000,
		ImageMaxPixels: 24000000, ImageThumbWidth: 400, ImageMediumWidth: 1200, ImageFullWidth: 2400})
	return p.Process(io.NewSectionReader(bytes.NewReader(data), 0, int64(len(data))), name)
}

func TestProcessJPEGAndPNG(t *testing.T) {
	photo, err := process(createTestJPEG(3000, 2000), "scan.JPEG")
	if err != nil {
		t.Fatal(err)
	}
	if photo.Width != 3000 || photo.Height != 2000 || photo.BlurHash == "" || len(photo.Variants) != 3 {
		t.Fatal("missing metadata or variants")
	}
	for name, w := range map[string]int{"thumb": 400, "medium": 1200, "full": 2400} {
		v := photo.Variants[name]
		if v.Width != w || !bytes.HasPrefix(v.Data, []byte("RIFF")) {
			t.Errorf("invalid %s", name)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 32, 20))); err != nil {
		t.Fatal(err)
	}
	small, err := process(data.Bytes(), "scan.png")
	if err != nil || small.Variants["thumb"].Width != 32 {
		t.Fatalf("small image: %v", err)
	}
}

func TestRejectedImages(t *testing.T) {
	jpegData := createTestJPEG(32, 20)
	for name, data := range map[string][]byte{"fake.png": jpegData, "bad.jpg": []byte("not a JPEG"), "bad.tif": jpegData, "truncated.jpeg": jpegData[:len(jpegData)-20], "huge.jpg": make([]byte, 20<<20+1)} {
		if _, err := process(data, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	// Alter only the IHDR and CRC. A full decode would encounter damaged data.
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]uint32{{8001, 1}, {1, 8001}, {6000, 4001}, {0x7fffffff, 0x7fffffff}} {
		data := buf.Bytes()
		binary.BigEndian.PutUint32(data[16:20], size[0])
		binary.BigEndian.PutUint32(data[20:24], size[1])
		binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
		_, err := process(data, "huge.png")
		if err == nil || (!strings.Contains(err.Error(), "exceeds") && size[0] != 0x7fffffff) {
			t.Errorf("size %v not rejected at header: %v", size, err)
		}
	}
}
